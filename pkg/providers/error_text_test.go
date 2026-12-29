package providers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers/common"
)

// answerOf is the error for an answer of a real server.
func answerOf(t *testing.T, status int, body string) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	resp, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return common.HandleErrorResponse(resp, server.URL)
}

// What the user wrote can come back in an error. It says nothing about the error.
func TestErrorsAreNotClassifiedByWhatTheServerRepeats(t *testing.T) {
	const chat = "rate limit, invalid api key, unauthorized, too many tokens, context_length_exceeded, timeout, overloaded"
	for _, body := range []string{
		`{"error":{"message":"unknown field"},"request":{"messages":[{"content":"` + chat + `"}]}}`,
		`{"request":"` + chat + `","message":"unknown field"}`,
		`{"detail":[{"loc":["body","x"],"msg":"unknown field","input":"` + chat + `"}]}`,
		`{"request":"` + chat + `"}`,
	} {
		for _, status := range []int{404, 422} { // without a meaning of their own
			err := answerOf(t, status, body)
			wrapped := fmt.Errorf("LLM call failed after retries: %w", err)
			for _, err := range []error{err, wrapped} {
				if got := ClassifyError(err, "p", "m"); got != nil {
					t.Errorf("%d %s\nis said to be %s", status, body, got.Reason)
				}
				if kind, ok := ClassifyAuthError(err); ok {
					t.Errorf("%d %s\nis said to be about the login: %s", status, body, kind)
				}
			}
			exhausted := &FallbackExhaustedError{Attempts: []FallbackAttempt{{Error: err}}}
			if text := ErrorText(exhausted); strings.Contains(text, "rate limit") {
				t.Errorf("%s", text)
			}
		}
	}
}

func TestErrorsAreClassifiedByTheWholeMessageAndTheCode(t *testing.T) {
	early := strings.Repeat("some words before it ", 60) // more than is shown
	for body, want := range map[string]FailoverReason{
		`{"error":{"message":"` + early + `rate limit reached"}}`:                FailoverRateLimit,
		`{"error":{"message":"no","code":"rate_limit_exceeded"}}`:                FailoverRateLimit,
		`{"type":"error","error":{"type":"overloaded_error","message":"Sorry"}}`: FailoverRateLimit,
		`{"error":{"message":"` + early + `","code":"context_length_exceeded"}}`: FailoverContextOverflow,
		early + "connection refused":                                             FailoverNetwork,
		`{"error":{"message":"Provider error","metadata":{"raw":"overloaded"}}}`: FailoverRateLimit,
	} {
		if got := ClassifyError(answerOf(t, 422, body), "p", "m"); got == nil || got.Reason != want {
			t.Errorf("%.200s: %v, want %s", body, got, want)
		}
	}
	err := answerOf(t, 400, `{"error":{"message":"`+early+`: invalid api key"}}`)
	if kind, _ := ClassifyAuthError(err); kind != AuthErrorInvalidAPIKey {
		t.Errorf("kind = %q", kind)
	}
}
