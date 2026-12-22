package openai_compat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers/common"
)

type streamServer struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

// newStreamServer answers request n (starting at 1) with respond.
func newStreamServer(
	t *testing.T, respond func(w http.ResponseWriter, body map[string]any, n int),
) *streamServer {
	t.Helper()
	s := &streamServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		n := len(s.bodies)
		s.mu.Unlock()
		respond(w, body, n)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *streamServer) stream(model string, opts ...Option) (*LLMResponse, []string, error) {
	var chunks []string
	response, err := NewProvider("key", s.URL, "", opts...).ChatStreamEvents(
		context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, model, nil,
		func(chunk StreamChunk) { chunks = append(chunks, chunk.Content) },
	)
	return response, chunks, err
}

func writeSSE(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
	}
}

const (
	helloEvent = `{"choices":[{"delta":{"content":"hello"}}]}`
	stopEvent  = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
)

func TestStreamAsksForUsage(t *testing.T) {
	s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) {
		writeSSE(w, helloEvent, stopEvent,
			`{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`, "[DONE]")
	})
	response, _, err := s.stream("m")
	if err != nil {
		t.Fatal(err)
	}
	options, _ := s.bodies[0]["stream_options"].(map[string]any)
	if options["include_usage"] != true {
		t.Errorf("stream_options = %v, want include_usage", s.bodies[0]["stream_options"])
	}
	if response.Usage == nil || response.Usage.PromptTokens != 7 || response.Usage.CompletionTokens != 3 {
		t.Errorf("usage = %+v, want 7 and 3", response.Usage)
	}
}

func TestStreamUsageOptionIsConfigurable(t *testing.T) {
	s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) { writeSSE(w, helloEvent) })
	custom := map[string]any{"include_usage": false}
	if _, _, err := s.stream("m", WithExtraBody(map[string]any{"stream_options": custom})); err != nil {
		t.Fatal(err)
	}
	if options, _ := s.bodies[0]["stream_options"].(map[string]any); options["include_usage"] != false {
		t.Errorf("stream_options = %v, want the value from extra_body", options)
	}
}

func TestStreamRemembersRejectedUsageOption(t *testing.T) {
	s := newStreamServer(t, func(w http.ResponseWriter, body map[string]any, _ int) {
		if _, ok := body["stream_options"]; ok && body["model"] == "old" {
			w.WriteHeader(http.StatusBadRequest)
			// The name of the field comes after the short error preview.
			_, _ = fmt.Fprintf(w, `{"error":{"detail":%q,"param":"stream_options"}}`, strings.Repeat("x", 400))
			return
		}
		writeSSE(w, helloEvent)
	})
	for call := 1; call <= 3; call++ {
		// Every call uses a new provider, as after a configuration reload.
		response, _, err := s.stream("old")
		if err != nil || response.Content != "hello" {
			t.Fatalf("call %d: %+v, %v", call, response, err)
		}
		if got := len(s.bodies); got != call+1 {
			t.Fatalf("after call %d: %d requests, want %d", call, got, call+1)
		}
	}
	if _, ok := s.bodies[3]["stream_options"]; ok {
		t.Error("the rejected field was sent again")
	}
	if _, _, err := s.stream("new"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.bodies[4]["stream_options"]; !ok {
		t.Error("another model on the same server must still ask for usage")
	}
}

func TestStreamDoesNotRepeatOtherErrors(t *testing.T) {
	for _, status := range []int{400, 401, 402, 403, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"maximum context length exceeded"}}`))
			})
			_, _, err := s.stream("m")
			var httpErr *common.HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
				t.Errorf("error = %v, want status %d", err, status)
			}
			if !strings.Contains(fmt.Sprint(err), "maximum context length") {
				t.Errorf("the server's message was lost: %v", err)
			}
			if len(s.bodies) != 1 {
				t.Errorf("%d requests, want 1", len(s.bodies))
			}
		})
	}
}

func TestStreamAcceptsPlainJSONFromServerWithoutStreaming(t *testing.T) {
	s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("\n" + `{"choices":[{"message":{"content":"whole answer","tool_calls":[{"id":"c1",` +
			`"function":{"name":"f","arguments":"{\"a\":1}"}}]}}],"usage":{"prompt_tokens":5}}`))
	})
	response, _, err := s.stream("m")
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "whole answer" || len(response.ToolCalls) != 1 || response.Usage == nil {
		t.Errorf("response = %+v", response)
	}
	if len(s.bodies) != 1 {
		t.Errorf("%d requests, want 1", len(s.bodies))
	}
}

func TestStreamErrorsInsideTheStream(t *testing.T) {
	t.Run("error event", func(t *testing.T) {
		s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) {
			writeSSE(w, `{"error":{"code":429,"message":"slow down"}}`)
		})
		_, _, err := s.stream("m")
		var httpErr *common.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != 429 || !strings.Contains(err.Error(), "slow down") {
			t.Errorf("error = %v, want status 429 with the message", err)
		}
	})
	t.Run("no events", func(t *testing.T) {
		s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) { writeSSE(w) })
		if response, _, err := s.stream("m"); err == nil {
			t.Errorf("an empty stream returned %+v, want an error", response)
		}
	})
}

func TestStreamToolCallsMatchNormalResponses(t *testing.T) {
	call := func(index int, id, name, args, extra string) string {
		return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"id":%q,"function":{"name":%q,"arguments":%q}%s}]}}]}`,
			index, id, name, args, extra)
	}
	for name, events := range map[string][]string{
		"split arguments": {
			call(0, "c1", "first", `{"n"`, ""), call(0, "", "", `:1}`, ""),
			call(1, "c2", "second", `{"n":2}`, ""),
		},
		"same index for every call": {call(0, "c1", "first", `{"n":1}`, ""), call(0, "c2", "second", `{"n":2}`, "")},
		"index starts at one":       {call(1, "c1", "first", `{"n":1}`, ""), call(2, "c2", "second", `{"n":2}`, "")},
		"id repeated in every part": {
			call(0, "c1", "first", `{"n"`, ""), call(0, "c1", "", `:1}`, ""),
			call(1, "c2", "second", `{"n":2}`, ""),
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) { writeSSE(w, events...) })
			response, _, err := s.stream("m")
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, tc := range response.ToolCalls {
				got += fmt.Sprintf("%s %s %v;", tc.ID, tc.Name, tc.Arguments)
			}
			if want := "c1 first map[n:1];c2 second map[n:2];"; got != want {
				t.Errorf("tool calls = %q, want %q", got, want)
			}
		})
	}
	t.Run("thought signature and finish reason", func(t *testing.T) {
		s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, _ int) {
			writeSSE(w, call(0, "c1", "first", `{}`, `,"extra_content":{"google":{"thought_signature":"sig"}}`),
				`{"choices":[{"delta":{},"finish_reason":"length"}]}`)
		})
		response, _, err := s.stream("m")
		if err != nil {
			t.Fatal(err)
		}
		tc := response.ToolCalls[0]
		if tc.ThoughtSignature != "sig" || tc.ExtraContent == nil || tc.ExtraContent.Google == nil {
			t.Errorf("tool call lost its thought signature: %+v", tc)
		}
		if response.FinishReason != "truncated" {
			t.Errorf("finish reason = %q, want truncated", response.FinishReason)
		}
	})
}

func TestStreamKeepsRequestTimeoutUntilTheAnswerStarts(t *testing.T) {
	release := make(chan struct{})
	s := newStreamServer(t, func(w http.ResponseWriter, _ map[string]any, n int) {
		if n == 1 {
			<-release
			return
		}
		writeSSE(w, helloEvent)
		w.(http.Flusher).Flush()
		time.Sleep(300 * time.Millisecond) // longer than the timeout
		writeSSE(w, stopEvent)
	})
	defer close(release)

	done := make(chan error, 1)
	go func() {
		_, _, err := s.stream("m", WithRequestTimeout(150*time.Millisecond))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "timeout") || errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want a timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a server that never answers blocked the request")
	}
	if response, _, err := s.stream("m", WithRequestTimeout(150*time.Millisecond)); err != nil || response.Content != "hello" {
		t.Errorf("a long stream was cut off: %+v, %v", response, err)
	}
}
