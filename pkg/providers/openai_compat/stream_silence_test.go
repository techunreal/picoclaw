package openai_compat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// silentServer starts its answer at once and then says nothing for a while, like a slow
// model that reads a long prompt.
func silentServer(t *testing.T, silence time.Duration) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(silence):
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestSilenceMayLastAsLongAsTheRequestTimeout(t *testing.T) {
	before := streamingReadIdleTimeout
	defer func() { streamingReadIdleTimeout = before }()
	if before != 5*time.Minute {
		t.Errorf("without a setting the limit is %v", before)
	}
	url := silentServer(t, 700*time.Millisecond)
	ask := func() (string, error) {
		resp, err := NewProvider("k", url, "", WithRequestTimeout(10*time.Second)).
			ChatStream(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "m", nil, nil)
		if err != nil {
			return "", err
		}
		return resp.Content, nil
	}
	streamingReadIdleTimeout = 100 * time.Millisecond // shorter than the setting of the model
	if text, err := ask(); err != nil || text != "hello" {
		t.Errorf("%q, %v", text, err)
	}

	// A shorter setting is about the start of the answer, it does not make the limit shorter.
	streamingReadIdleTimeout = 30 * time.Second
	if text, err := ask(); err != nil || text != "hello" {
		t.Errorf("%q, %v", text, err)
	}
}

func TestStopEndsTheSilence(t *testing.T) {
	url := silentServer(t, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	_, err := NewProvider("k", url, "", WithRequestTimeout(20*time.Minute)).
		ChatStream(ctx, []Message{{Role: "user", Content: "hi"}}, nil, "m", nil, nil)
	if took := time.Since(start); err == nil || took > 5*time.Second {
		t.Errorf("after %v: %v", took, err)
	}
}
