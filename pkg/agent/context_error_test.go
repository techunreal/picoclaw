//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/common"
	"github.com/sipeed/picoclaw/pkg/providers/openai_compat"
)

func badRequest(message string) error {
	return &common.HTTPError{StatusCode: 400, BodyPreview: `{"error":{"message":"` + message + `"}}`}
}

func (c *compactionTest) refuse(refuse func(request stepRequest) error) {
	c.model.mu.Lock()
	defer c.model.mu.Unlock()
	c.model.refuse = refuse
}

const outputTooLarge = "max_tokens is too large: 32768. This model supports at most 8192 completion tokens, whereas you provided 32768."

// A setting that the model does not take says nothing about the length of the chat.
func TestRefusedOutputLimitLeavesTheChatAlone(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 20, nil)
	c.refuse(func(stepRequest) error { return badRequest(outputTooLarge) })
	for range 3 {
		c.say(t, "chat", nil, "refused")
	}
	c.expectSummaries(t, "after the refusals", 0)
	said := c.said.in("chat")
	if !strings.Contains(said, "at most 8192 completion tokens") {
		t.Error("the user does not see what the provider said")
	}
	if strings.Contains(said, "Context window exceeded") || strings.Contains(said, "left out") {
		t.Errorf("the chat talks about its length:\n%.600s", said[strings.Index(said, "Context"):])
	}
	c.refuse(nil)
	c.say(t, "chat", nil, "again")
	if seen := c.last(t); !strings.Contains(seen.all, "topic0 ") || !strings.Contains(seen.all, "topic19 ") ||
		strings.Contains(seen.system, "left out") {
		t.Errorf("the model does not read the whole chat any more, summary %q", c.summaryOf(t, "chat"))
	}
}

// expectWhole checks that the model still reads every message.
func (c *compactionTest) expectWhole(t *testing.T, turns int) {
	t.Helper()
	c.refuse(nil)
	c.say(t, "chat", nil, "again")
	seen := c.last(t)
	for i := range turns {
		if !strings.Contains(seen.all, fmt.Sprintf("topic%d ", i)) {
			t.Errorf("the model does not read topic%d any more", i)
		}
	}
	if summary := c.summaryOf(t, "chat"); summary != "" {
		t.Errorf("there is a summary: %q", summary)
	}
}

// The model can have less room than the settings say.
func TestPromptThatIsTooLongForTheProviderIsSummarized(t *testing.T) {
	for name, message := range map[string]string{
		"context": "This model's maximum context length is 10000 tokens. However, your messages resulted in more tokens. " +
			"(parameter max_tokens)",
		"input limit": "InvalidParameter: Range of input length should be [1, 30720]",
	} {
		t.Run(name, func(t *testing.T) {
			c := newCompactionTest(t, 100_000)
			c.fill(t, "chat", "topic", 20, nil)
			c.refuse(func(request stepRequest) error {
				if estimateSent(request.messages, request.tools) > 10_000 {
					return badRequest(message)
				}
				return nil
			})
			c.say(t, "chat", nil, "question")
			if len(c.summaries()) == 0 || !strings.Contains(c.summaryOf(t, "chat"), "SUMMARY") {
				t.Fatalf("no summary was made: %q", c.summaryOf(t, "chat"))
			}
			if seen := c.last(t); seen.task != "question" || strings.Contains(seen.all, "topic0 ") {
				t.Error("the question was not asked again with the summary")
			}
			if said := c.said.in("chat"); !strings.HasSuffix(said, "done") {
				t.Errorf("there is no answer:\n%.300s", said[max(len(said)-300, 0):])
			}
		})
	}
}

func TestRateLimitLeavesTheChatAlone(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.cfg.Agents.Defaults.LLMRetryBackoffSecs = 1
	c.fill(t, "chat", "topic", 20, nil)
	c.refuse(func(stepRequest) error {
		return &common.HTTPError{StatusCode: 429, BodyPreview: "Request too large for this model on tokens per minute (TPM): Limit 6000, Requested 15000"}
	})
	c.say(t, "chat", nil, "refused")
	c.expectSummaries(t, "after the rate limit", 0)
	if said := c.said.in("chat"); !strings.Contains(said, "tokens per minute") || strings.Contains(said, "Context window exceeded") {
		t.Error("the user does not see the rate limit, or the chat talks about its length")
	}
	c.expectWhole(t, 20)
}

// The provider says that the prompt is too long, but the summary fails for another reason.
func TestNothingIsLeftOutWhenTheSummaryIsRefused(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.cfg.Agents.Defaults.LLMRetryBackoffSecs = 1
	c.fill(t, "chat", "topic", 20, nil)
	c.refuse(func(request stepRequest) error {
		if strings.Contains(request.messages[len(request.messages)-1].Content, summaryHeadings) {
			return badRequest(outputTooLarge)
		}
		return badRequest("context_length_exceeded")
	})
	c.say(t, "chat", nil, "refused")
	if len(c.summaries()) == 0 {
		t.Error("no summary was tried")
	}
	if said := c.said.in("chat"); !strings.Contains(said, "context_length_exceeded") || strings.Contains(said, "does not read") {
		t.Error("the user does not see the error, or messages were left out")
	}
	c.expectWhole(t, 20)
}

func TestContextErrors(t *testing.T) {
	const small, large, usable = 5_000, 80_000, 100_000
	never := []string{
		outputTooLarge,
		"max_tokens: 32768 > 8192, which is the maximum allowed number of output tokens for this model",
		"Invalid max_tokens value, the valid range of max_tokens is [1, 8192]",
		"`max_tokens` must be less than or equal to `8192`, the maximum value for `max_tokens` is less than the `context_window` for this model",
		"InvalidParameter: Range of max_tokens should be [1, 8192]",
		"it has a maxOutputTokens value of 65536 but the supported range is from 1 (inclusive) to 8193 (exclusive)",
		"max_tokens must be greater than thinking.budget_tokens",
		"max_tokens (200000) exceeds the model's context window (131072)",
		"InvalidParameter: temperature should be in [0, 2)",
		"Output token limit exceeded",
		"Request too large on tokens per minute (TPM): Limit 6000, Requested 15000",
		"too many tokens per day",
		"rate limit reached: too many tokens",
		"model not found",
		"InvalidParameter: The image length and width do not meet the model restrictions",
		"<400> InternalError.Algo.InvalidParameter: The image length and width do not meet the model restrictions. [height:5 or width:5 must be larger than 10]",
	}
	always := []string{
		"context_length_exceeded", "context_window_exceeded", "maximum context length", "prompt is too long",
		"This model's maximum context length is 8192 tokens. However, you requested 9000 tokens (5000 in the messages, 4000 in the completion).",
		"'max_tokens' is too large: 32768. This model's maximum context length is 40960 tokens and your request has 10000 input tokens",
		"input length and `max_tokens` exceed context limit: 188240 + 21333 > 200000",
		"Your input exceeds the context window of this model. Please adjust your input and try again.",
		"the request exceeds the available context size, try increasing it",
		"InvalidParameter: Range of input length should be [1, 30720]",
		"InvalidParameter: Total message token length exceed model limit",
		"InvalidParameter: Total tokens of image and text exceed max message tokens",
		"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576).",
		"ValidationException: Input is too long for requested model.",
		"This model's maximum prompt length is 131072 but the request contains 537812 tokens.",
		"`inputs` tokens + `max_new_tokens` must be <= 4096. Given: 4000 `inputs` tokens and 1000 `max_new_tokens`",
		"too many tokens: total number of tokens in the prompt cannot exceed 4081",
		"Prompt exceeds max length",
		"The prompt exceeds the maximum length of the model",
	}
	bySize := []string{"token limit exceeded", "too many tokens", "Request too large", "InvalidParameter: length"}
	check := func(text string, tokens int, want bool) {
		t.Helper()
		if got := isContextLengthError(badRequest(text), tokens, usable); got != want {
			t.Errorf("%d tokens, %q: %v, want %v", tokens, text, got, want)
		}
	}
	for _, tokens := range []int{small, large} {
		for _, text := range never {
			check(text, tokens, false)
		}
		for _, text := range always {
			check(text, tokens, true)
		}
	}
	for _, text := range bySize {
		check(text, small, false)
		check(text, large, true)
	}
	// The settings can say too much, but the provider says how much it takes.
	check("Your request exceeded model token limit: 8192", 6_000, true)
	check("Your request exceeded model token limit: 262,144", small, false)
	for _, err := range []error{
		nil, context.DeadlineExceeded, fmt.Errorf("send request: %w (Client.Timeout exceeded while awaiting headers)", context.DeadlineExceeded),
		errors.New("status: 429 too many tokens"), errors.New("connection reset by peer"),
	} {
		if isContextLengthError(err, large, usable) {
			t.Errorf("%v is said to be about the length", err)
		}
	}
}

// A summary may ask for more than the answers of the chat, for the thoughts of the model. Some
// models do not allow that, although the chat itself works.
func TestSummaryAsksForNoMoreThanTheModelGives(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 6, nil)
	c.refuse(func(request stepRequest) error {
		if asked, _ := request.opts["max_tokens"].(int); asked > c.agent.MaxTokens {
			return badRequest(fmt.Sprintf("max_tokens is too large: %d. This model supports at most %d completion tokens",
				asked, c.agent.MaxTokens))
		}
		return nil
	})
	if before, after, err := c.compact(t, "chat", ""); err != nil || after >= before {
		t.Fatalf("from %d to %d, %v", before, after, err)
	}
	c.expectSummaries(t, "the refused one and the one after it", 2)
}

// refusal is the error that a chat gets when a server at home answers with this message.
func refusal(t *testing.T, status int, header http.Header, body string) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	_, err := openai_compat.NewProvider("key", server.URL, "").ChatStream(t.Context(),
		[]providers.Message{{Role: "user", Content: "hi"}}, nil, "m", nil, nil)
	if err == nil {
		t.Fatal("the server refused nothing")
	}
	return err
}

// What counts can come late in the message.
func TestErrorsAreReadToTheEnd(t *testing.T) {
	before := strings.Repeat("The request was not accepted. ", 11)[:300]
	const usable = 100_000
	for text, want := range map[string]bool{
		"This model's maximum context length is 10000 tokens, too many tokens were sent": true,
		outputTooLarge: false,
	} {
		err := refusal(t, 400, nil, `{"error":{"message":"`+before+text+`"}}`)
		for _, tokens := range []int{5_000, 80_000} {
			if got := isContextLengthError(err, tokens, usable); got != want {
				t.Errorf("%d tokens, %q: %v, want %v", tokens, text, got, want)
			}
		}
		if got := isAnswerLimitError(err); got == want {
			t.Errorf("%q: about the length of the answer: %v", text, got)
		}
		if !strings.Contains(err.Error(), text) {
			t.Errorf("the user does not see the end: %v", err)
		}
	}
	// "too many tokens" could mean the prompt. The end of the message says what is meant.
	err := refusal(t, 400, nil, `{"error":{"message":"too many tokens `+strings.Repeat("x", 1200)+` max_tokens"}}`)
	if isContextLengthError(err, 80_000, usable) {
		t.Error("only the part that is shown was read")
	}
	echo := `{"error":{"message":"unknown field"},"request":{"content":"maximum context length, does not support images"}}`
	if err := refusal(t, 400, nil, echo); isContextLengthError(err, 80_000, usable) || isVisionUnsupportedError(err) {
		t.Error("the words of the user were taken for the error")
	}
}

// Servers have their own names for the message and the code.
func TestContextErrorsWithOtherNames(t *testing.T) {
	for body, want := range map[string]bool{
		`{"error_code":336007,"error_msg":"the max input tokens is 5000, prompt is too long"}`:       true,
		`{"Message":"Input is too long for requested model. prompt is too long"}`:                    true,
		`{"Error":{"Code":"context_length_exceeded","Message":"refused"}}`:                           true,
		`{"ERROR_CODE":"context_length_exceeded","ERROR_MSG":"refused"}`:                             true,
		`{"error_msg":"unknown field","Request":{"Message":"prompt is too long"}}`:                   false,
		`{"Message":"unknown field","Input":"prompt is too long","Prompt":"maximum context length"}`: false,
		`{"Messages":[{"Content":"prompt is too long"}],"error_code":1}`:                             false,
	} {
		err := refusal(t, 400, nil, body)
		if got := isContextLengthError(err, 80_000, 100_000); got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
		if want && strings.Contains(err.Error(), "{") {
			t.Errorf("the chat shows JSON: %v", err)
		}
	}
}
