//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers"
)

// A server can begin an answer well and say in it what is wrong. Its error then has no status.
func TestErrorInsideAStreamDoesNotSendASecondRequestAtOnce(t *testing.T) {
	const again, gaveUp, normal = "stream, stream", "stream", "stream, normal"
	for _, tc := range []struct{ event, want string }{
		{`{"message":"Rate limit reached","code":"rate_limit_exceeded"}`, again},
		{`{"message":"Rate limit reached. Limit 500, used 500","code":"rate_limit_exceeded"}`, again},
		{`{"type":"overloaded_error","message":"Overloaded"}`, again},
		{`"connection reset by peer"`, again},
		{`{"message":"read timed out"}`, again},
		{`{"message":"slow down","code":429}`, again},
		{`{"message":"Invalid API key","code":"invalid_api_key"}`, gaveUp},
		{`{"message":"insufficient credits"}`, gaveUp},
		// The server may only have a problem with streams.
		{`{"message":"streaming is not supported"}`, normal},
		{`{"message":"cannot stream","code":500}`, normal},
	} {
		t.Run(tc.event, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var requests []string
			var at []time.Time
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Stream bool }
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				defer mu.Unlock()
				at = append(at, time.Now())
				if !body.Stream {
					requests = append(requests, "normal")
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"the answer"},"finish_reason":"stop"}]}`))
					return
				}
				requests = append(requests, "stream")
				w.Header().Set("Content-Type", "text/event-stream")
				if len(requests) == 1 {
					fmt.Fprintf(w, "data: {\"error\":%s}\n\n", tc.event)
					return
				}
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"the answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			al, _ := newDefaultStreamingLoop(t, plainModel, true, providers.NewHTTPProvider("key", server.URL, ""))
			got, err := al.runAgentLoop(t.Context(), al.GetRegistry().GetDefaultAgent(),
				configuredStreamingProcessOptions("pico"))
			mu.Lock()
			defer mu.Unlock()
			if sent := strings.Join(requests, ", "); sent != tc.want {
				t.Fatalf("requests: %s; want %s", sent, tc.want)
			}
			if tc.want == gaveUp {
				if err == nil {
					t.Errorf("no error, but %q", got)
				}
				return
			}
			if err != nil || got != "the answer" {
				t.Errorf("%q, %v", got, err)
			}
			if pause := at[1].Sub(at[0]); tc.want == again && pause < time.Second {
				t.Errorf("sent again after %v", pause)
			}
		})
	}
}
