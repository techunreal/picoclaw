package openai_compat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/providers/common"
)

const testKey = "sk-test-0123456789abcdef"

// refusals returns what a chat gets when the server answers like this: without a stream,
// with one, and for a status of 200 inside the stream.
func refusals(t *testing.T, status int, contentType, body string, opts ...Option) []error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	p := NewProvider(testKey, server.URL, "", opts...)
	messages := []Message{{Role: "user", Content: "hi"}}
	_, plain := p.Chat(context.Background(), messages, nil, "m", nil)
	_, stream := p.ChatStream(context.Background(), messages, nil, "m", nil, nil)
	if plain == nil || stream == nil {
		t.Fatalf("no error: %v, %v", plain, stream)
	}
	return []error{plain, stream}
}

func TestErrorShowsTheWholeMessageOfTheServer(t *testing.T) {
	const start = "not enough VRAM to grow the attention cache to 12288 rows (176 MiB more; 11 of 12 GiB are in use). "
	message := start + strings.Repeat("ş", 300) + " THE END"
	for name, body := range map[string]string{
		"error.message": `{"error":{"type":"server_error","message":"` + message + `","code":null}}`,
		"error":         `{"error":"` + message + `"}`,
		"message":       `{"object":"error","message":"` + message + `"}`,
		"detail":        `{"detail":"` + message + `"}`,
		"list":          `[{"error":{"code":400,"message":"` + message + `"}}]`,
		"validation":    `{"detail":[{"loc":["body","messages"],"msg":"` + message + `","input":"what the user wrote"}]}`,
		"JSON in text":  `{"error":{"message":"{\"error\":{\"message\":\"` + message + `\"}}"}}`,
		"error_msg":     `{"error_code":336007,"error_msg":"` + message + `","id":"as-1"}`,
		"Message":       `{"Message":"` + message + `"}`,
		"both cases":    `{"MESSAGE":"another one","Message":"","message":"` + message + `"}`,
		"Errors":        `{"Errors":[{"Msg":"` + message + `","Input":"what the user wrote"}]}`,
		"plain text":    message,
	} {
		for _, err := range refusals(t, http.StatusBadRequest, "application/json", body) {
			if text := err.Error(); !strings.Contains(text, message) || !strings.Contains(text, "Status: 400") ||
				strings.Contains(text, "{") || strings.Contains(text, "what the user wrote") {
				t.Errorf("%s: %s", name, text)
			}
		}
	}
}

func TestErrorIsNotLongerThanAThousandCharacters(t *testing.T) {
	long := strings.Repeat("ğ", 5000)
	for _, body := range []string{`{"error":{"message":"` + long + `"}}`, long, `{"what":"` + long + `"}`} {
		for _, err := range refusals(t, http.StatusBadRequest, "application/json", body) {
			letters := strings.Count(err.Error(), "ğ")
			if letters < 900 || letters > 1000 || !utf8.ValidString(err.Error()) || !strings.HasSuffix(err.Error(), "...") {
				t.Errorf("%d letters, valid %v", letters, utf8.ValidString(err.Error()))
			}
		}
	}
	// Not even a server that never stops can fill the memory.
	endless := `{"error":{"message":"` + strings.Repeat("a", 5<<20) + `"}}`
	for _, err := range refusals(t, http.StatusBadRequest, "application/json", endless) {
		var httpErr *common.HTTPError
		if !errors.As(err, &httpErr) || len(httpErr.Text()) > 2<<20 || len(err.Error()) > 1200 {
			t.Errorf("%d characters are kept", len(httpErr.Text()))
		}
	}
}

func TestErrorInsideAStreamShowsTheWholeMessage(t *testing.T) {
	message := strings.Repeat("reason ", 60) + "THE END"
	for _, code := range []string{`503`, `"503"`, `"server_error"`} {
		event := fmt.Sprintf("data: {\"error\":{\"code\":%s,\"message\":\"%s Bearer %s\"}}\n\n", code, message, testKey)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(event))
		}))
		_, err := NewProvider(testKey, server.URL, "").ChatStream(
			context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, "m", nil, nil)
		server.Close()
		if err == nil || !strings.Contains(err.Error(), message) || strings.Contains(err.Error(), testKey) {
			t.Errorf("code %s: %v", code, err)
		}
		var httpErr *common.HTTPError
		if isStatus := errors.As(err, &httpErr) && httpErr.StatusCode == 503; isStatus == strings.Contains(code, "server") {
			t.Errorf("code %s: %#v", code, httpErr)
		}
	}
}

// A server can repeat the headers of a request in its error.
func TestErrorNeverHasTheKey(t *testing.T) {
	headers := WithCustomHeaders(map[string]string{"X-Proxy-Token": "secret-of-the-proxy"})
	echo := "wrong key " + testKey + " and secret-of-the-proxy"
	for contentType, body := range map[string]string{
		"application/json":       `{"error":{"message":"` + echo + `"}}`,
		"application/json; list": `{"request":{"headers":"` + echo + `"}}`,
		"text/plain":             echo,
		"text/html":              "<html>" + echo + "</html>",
	} {
		for _, err := range refusals(t, http.StatusUnauthorized, contentType, body, headers) {
			var httpErr *common.HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("%T", err)
			}
			for _, text := range []string{err.Error(), httpErr.Text(), httpErr.BodyPreview} {
				if strings.Contains(text, testKey) || strings.Contains(text, "secret-of-the-proxy") {
					t.Errorf("%s: %s", contentType, text)
				}
			}
		}
	}
}
