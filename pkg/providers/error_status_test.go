package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"

	anthropicmessages "github.com/sipeed/picoclaw/pkg/providers/anthropic_messages"
	"github.com/sipeed/picoclaw/pkg/providers/azure"
	"github.com/sipeed/picoclaw/pkg/providers/common"
)

// refusal is what a server answers. The limits in its text are no status.
type refusal struct {
	status int
	want   FailoverReason
}

var refusals = []refusal{
	{429, FailoverRateLimit},
	{503, FailoverTimeout},
	{529, FailoverTimeout},
	{500, FailoverTimeout},
	{401, FailoverAuth},
	{402, FailoverBilling},
	{400, FailoverFormat},
}

const refusalText = `{"type":"error","error":{"type":"some_error","message":"Limit 500, used 401 of 403, maximum 512"}}`

// Every kind of provider, with the real library that it uses and a real answer.
func TestStatusOfEveryProvider(t *testing.T) {
	ask := func(provider LLMProvider, model string) error {
		_, err := provider.Chat(context.Background(), []Message{{Role: "user", Content: "hello"}}, nil, model, map[string]any{"max_tokens": 100})
		return err
	}
	kinds := map[string]func(url string) error{
		"openai_compat": func(url string) error { return ask(NewHTTPProvider("key", url, ""), "m") },
		"anthropic-sdk-go": func(url string) error {
			return ask(NewClaudeProviderWithBaseURL("key", url), "claude-sonnet-5-6")
		},
		"anthropic_messages": func(url string) error {
			return ask(anthropicmessages.NewProvider("key", url, ""), "claude-sonnet-5-6")
		},
		"azure": func(url string) error { return ask(azure.NewProvider("key", url, "", ""), "m") },
		"openai-go (codex)": func(url string) error {
			client := openai.NewClient(option.WithBaseURL(url), option.WithAPIKey("key"))
			stream := client.Responses.NewStreaming(context.Background(), responses.ResponseNewParams{Model: "m"})
			defer stream.Close()
			for stream.Next() {
			}
			return fmt.Errorf("codex API call: %w", stream.Err())
		},
	}
	for name, call := range kinds {
		for _, r := range refusals {
			t.Run(fmt.Sprintf("%s %d", name, r.status), func(t *testing.T) {
				t.Parallel()
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Should-Retry", "false") // the libraries would try again
					w.WriteHeader(r.status)
					fmt.Fprint(w, refusalText)
				}))
				defer server.Close()
				expectFailure(t, call(server.URL), r.want, r.status)
			})
		}
	}
}

func expectFailure(t *testing.T, err error, want FailoverReason, status int) {
	t.Helper()
	failure := ClassifyError(err, "p", "m")
	switch {
	case failure == nil:
		if want != "" {
			t.Errorf("not recognized, want %s: %v", want, err)
		}
	case failure.Reason != want || failure.Status != status:
		t.Errorf("%s with status %d, want %s with %d: %v", failure.Reason, failure.Status, want, status, err)
	}
}

func TestStatusOfBedrock(t *testing.T) {
	for _, r := range refusals {
		err := fmt.Errorf("bedrock converse: %w", &smithy.OperationError{
			ServiceID: "Bedrock Runtime", OperationName: "Converse",
			Err: &awshttp.ResponseError{RequestID: "abc-503", ResponseError: &smithyhttp.ResponseError{
				Response: &smithyhttp.Response{Response: &http.Response{StatusCode: r.status}},
				Err:      errors.New("SomeException: Limit 500, used 401 of 403"),
			}},
		})
		expectFailure(t, err, r.want, r.status)
		// The same as text only, for example from another program.
		expectFailure(t, errors.New(err.Error()), r.want, r.status)
	}
}

// Without a status of its own an error is recognized by its text.
func TestStatusInAText(t *testing.T) {
	for _, tc := range []struct {
		text   string
		want   FailoverReason
		status int
	}{
		// Texts of the libraries and of PicoClaw.
		{`antigravity API error (HTTP 503): <html>`, FailoverTimeout, 503},
		{`antigravity API error (HTTP 429): <html>`, FailoverRateLimit, 429},
		{`POST "https://api.anthropic.com/v1/messages": 529  (Request-ID: req_1) {"type":"error"}`, FailoverTimeout, 529},
		{`POST "https://api.anthropic.com/v1/messages": 529 {"type":"error"}`, FailoverTimeout, 529},
		{`POST "https://api.anthropic.com/v1/messages": 429 Too Many Requests {"type":"error"}`, FailoverRateLimit, 429},
		{`POST "https://chatgpt.com/backend-api/codex/responses": 503 Service Unavailable {"detail":"Limit 500"}`, FailoverTimeout, 503},
		{`POST "https://chatgpt.com/backend-api/codex/responses": 429 Too Many Requests {}`, FailoverRateLimit, 429},
		{`POST "https://api.anthropic.com/v1/messages": 529 `, FailoverTimeout, 529},
		{`operation error Bedrock Runtime: Converse, https response error StatusCode: 503, RequestID: 1, x`, FailoverTimeout, 503},
		{`operation error Bedrock Runtime: Converse, https response error StatusCode: 429, RequestID: 1, x`, FailoverRateLimit, 429},
		{`rate limited (429): {}`, FailoverRateLimit, 429},
		{`service unavailable (503): {}`, FailoverTimeout, 503},
		{`API request failed with status 529: {}`, FailoverTimeout, 529},
		{"API request failed:\n  Status: 503\n  Body:   Limit 429", FailoverTimeout, 503},
		// Others.
		{`error 429`, FailoverRateLimit, 429},
		{`HTTP 503`, FailoverTimeout, 503},
		{`HTTP/2 503`, FailoverTimeout, 503},
		{`HTTP error 503`, FailoverTimeout, 503},
		{`code: 500`, FailoverTimeout, 500},
		{`{"code":500}`, FailoverTimeout, 500},
		{`{"status":503,"message":"x"}`, FailoverTimeout, 503},
		{`error code: 529`, FailoverTimeout, 529},
		{`error=503`, FailoverTimeout, 503},
		{`http_429`, FailoverRateLimit, 429},
		{`[503] try later`, FailoverTimeout, 503},
		{`502 Bad Gateway`, FailoverTimeout, 502},
		{`503`, FailoverTimeout, 503},
		{`429: slow down`, FailoverRateLimit, 429},
		{`upstream: 503`, FailoverTimeout, 503},
		{`the upstream returned 503`, FailoverTimeout, 503},
		{`the server responded with a 529`, FailoverTimeout, 529},
		{`too much traffic, 429`, FailoverRateLimit, 429},
		{`the gateway says 503 and nothing else`, FailoverTimeout, 503},
		{`request 345 failed with 503`, FailoverTimeout, 503},
		{`unexpected status code 402 for limit 500`, FailoverBilling, 402},
		{`401 token expired`, FailoverAuth, 401},
		{`usage limit (429)`, FailoverRateLimit, 429},

		// Numbers that are no status.
		{`Rate limit reached. Limit 500, used 500`, FailoverRateLimit, 0},
		{`Rate limit reached for m: Limit: 500 / min. Current: 503 / min.`, FailoverRateLimit, 0},
		{`Rate limit reached for m on tokens per min (TPM): Limit 500, Requested 503.`, FailoverRateLimit, 0},
		{`500 requests per minute are allowed: too many requests`, FailoverRateLimit, 0},
		{`used 429 of 500`, "", 0},
		{`used 401 of 500 images`, "", 0},
		{`maximum 512 tokens`, "", 0},
		{`maximum 402 tokens, maximum 403 tokens`, "", 0},
		{`max_tokens must be <= 500`, "", 0},
		{`error: 500 tokens are the most`, "", 0},
		{`Limit 500`, "", 0},
		{`Limit 1,500 or 4.500 or 1429`, "", 0},
		{`the prompt has more than 503 messages`, "", 0},
		{`at most 500 characters`, "", 0},
		{`received 503 tokens`, "", 0},
		{`Overloaded, limit 500`, FailoverRateLimit, 0},
		{`invalid api key, 500 requests left`, FailoverAuth, 0},
	} {
		expectFailure(t, errors.New(tc.text), tc.want, tc.status)
		wrapped := fmt.Errorf("claude API call: %w", errors.New(tc.text))
		reason := FailoverReason("")
		if failure := ClassifyError(wrapped, "p", "m"); failure != nil {
			reason = failure.Reason
		}
		if reason != tc.want {
			t.Errorf("%q, want %q: %v", reason, tc.want, wrapped)
		}
	}
}

// A server can repeat the whole request in its message.
func TestStatusInALongText(t *testing.T) {
	long := strings.Repeat("at most 500 tokens, ", 50_000)
	start := time.Now()
	for range 3 {
		if status := extractHTTPStatus(long) + guessHTTPStatus(long); status != 0 {
			t.Fatalf("status %d", status)
		}
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("it took %v", took)
	}
	expectFailure(t, errors.New(long), "", 0)
	expectFailure(t, errors.New("HTTP 503: "+long), FailoverTimeout, 503)
	expectFailure(t, errors.New(long+"error 429"), FailoverRateLimit, 429)
}

// An error inside of a stream has its status in the code of its body, if anywhere.
func TestStatusInsideOfAStream(t *testing.T) {
	for _, tc := range []struct {
		body   string
		want   FailoverReason
		status int
	}{
		{`{"message":"Rate limit reached. Limit 500, used 500","code":"rate_limit_exceeded"}`, FailoverRateLimit, 0},
		{`{"message":"Limit 500, used 500","type":"rate_limit_error"}`, FailoverRateLimit, 0},
		{`{"message":"Limit 500, used 500","code":429}`, FailoverRateLimit, 429},
		{`{"message":"Limit 429, used 401","code":"503"}`, FailoverTimeout, 503},
		{`{"message":"cannot stream","code":500}`, FailoverTimeout, 500},
		{`{"message":"error 429"}`, FailoverRateLimit, 429},
		{`{"message":"HTTP 503"}`, FailoverTimeout, 503},
		{`{"message":"at most 512 tokens","code":"invalid_request_error"}`, "", 0},
		{`{"message":"at most 500 tokens","code":1210}`, "", 0},
	} {
		expectFailure(t, common.NewStreamError(0, []byte(tc.body), nil), tc.want, tc.status)
	}
}
