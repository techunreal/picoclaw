//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type compactionTest struct {
	*stepTest
	agent *AgentInstance
}

// newCompactionTest has a model with room for usable tokens besides the system message, the
// tools and the answer.
func newCompactionTest(t *testing.T, usable int) *compactionTest {
	t.Helper()
	c := &compactionTest{stepTest: newStepTest(t)}
	c.agent = c.al.GetRegistry().GetDefaultAgent()
	c.setRoom(usable)
	return c
}

func (c *compactionTest) setRoom(usable int) {
	fixed := computeFixedTokens(c.agent)
	mu := c.agent.modelStateMutex()
	mu.Lock()
	defer mu.Unlock()
	c.agent.ContextWindow = fixed + usable + c.agent.MaxTokens
	c.agent.storeModelSnapshotLocked()
}

func computeFixedTokens(agent *AgentInstance) int {
	system, _ := estimateSystemContextTokens(agent, "", "")
	return system + EstimateToolDefsTokens(agent.Tools.ToProviderDefs())
}

func (c *compactionTest) summaries() []stepRequest {
	c.model.mu.Lock()
	defer c.model.mu.Unlock()
	return slices.Clone(c.model.summaries)
}

func (c *compactionTest) expectSummaries(t *testing.T, when string, want int) {
	t.Helper()
	if got := len(c.summaries()); got != want {
		t.Errorf("%s: %d requests for a summary, want %d", when, got, want)
	}
}

func (c *compactionTest) last(t *testing.T) stepRequest {
	t.Helper()
	all := c.requestsAfter(0)
	return all[len(all)-1]
}

func (c *compactionTest) key(t *testing.T, chat string) string {
	t.Helper()
	return c.chat(chat)[0].Meta.Key
}

func (c *compactionTest) stored(t *testing.T, chat string) string {
	t.Helper()
	return sessionTexts(c.agent.Sessions.GetHistory(c.key(t, chat)))
}

// long is a message with about this many tokens.
func long(name string, tokens int) string { return name + " " + strings.Repeat("some text ", tokens/4) }

// fill talks about name0, name1 and so on, 500 tokens each.
func (c *compactionTest) fill(t *testing.T, chat, name string, turns int, raw map[string]string) {
	t.Helper()
	for i := range turns {
		c.say(t, chat, raw, long(fmt.Sprintf("%s%d", name, i), 500))
	}
}

func TestChatStaysAsItIsBelowThePercentage(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 40, nil) // many messages, little text
	c.expectSummaries(t, "below", 0)
	if seen := c.last(t).all; !strings.Contains(seen, "topic0 ") || !strings.Contains(seen, "topic39 ") {
		t.Error("the model does not read the whole chat")
	}
}

func TestChatIsSummarizedOnceAtThePercentage(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	room := c.agent.contextRoom()
	turns := 0
	for ; len(c.summaries()) == 0 && turns < 60; turns++ {
		before := c.last0()
		c.say(t, "chat", nil, long(fmt.Sprintf("topic%d", turns), 500))
		if size := c.agent.promptTokens(c.last(t).messages, c.last(t).tools); len(c.summaries()) == 0 && size > room.limit+100 {
			t.Fatalf("nothing was summarized with %d tokens, the limit is %d", size, room.limit)
		} else if len(c.summaries()) == 1 {
			full := c.agent.promptTokens(before.messages, before.tools)
			if full < room.limit*9/10 {
				t.Errorf("summarized already after %d tokens, the limit is %d", full, room.limit)
			}
			if size > full*6/10 {
				t.Errorf("the prompt only went from %d to %d", full, size)
			}
		}
	}
	summary := c.summaries()[0]
	seen := c.last(t)
	if !strings.Contains(seen.system, "SUMMARY1") || strings.Contains(seen.all, "topic0 ") {
		t.Errorf("the model does not read the summary instead of the messages:\n%.2000s", seen.all)
	}
	// The newest turns stay, as far as there is room for them.
	if last := fmt.Sprintf("topic%d ", turns-1); !strings.Contains(seen.all, last) {
		t.Errorf("%s is missing", last)
	}
	// The same start as before, the request last, and the tools as always.
	texts := contents(summary.messages)
	if earlier := contents(c.requestsAfter(0)[1].messages); !slices.Equal(texts[:len(earlier)], earlier) {
		t.Error("the request for the summary starts in another way than the chat")
	}
	if len(summary.tools) == 0 || len(summary.tools) != len(seen.tools) {
		t.Errorf("the request for the summary has %d tools, the chat %d", len(summary.tools), len(seen.tools))
	}
	if ask := texts[len(texts)-1]; strings.Count(ask, outside.SummaryRule) != 1 {
		t.Errorf("the rule for text from outside is missing: %s", ask)
	}
	// Everything is still in the chat.
	if stored := c.stored(t, "chat"); !strings.Contains(stored, "topic0 ") || strings.Contains(stored, "SUMMARY1") {
		t.Error("the chat does not have its old messages, or it has the summary")
	}

	// Then it is left alone again, and the start of the prompt stays the same.
	c.say(t, "chat", nil, "after")
	c.say(t, "chat", nil, "and after that")
	c.expectSummaries(t, "after the summary", 1)
	all := c.requestsAfter(0)
	expectStart(t, all[len(all)-2], all[len(all)-1])
	if all[len(all)-2].system != seen.system {
		t.Error("the system message changed after the summary")
	}
}

func (c *compactionTest) last0() stepRequest {
	if all := c.requestsAfter(0); len(all) > 0 {
		return all[len(all)-1]
	}
	return stepRequest{}
}

func TestNextSummaryIsMadeOfTheEarlierOne(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	for i := 0; len(c.summaries()) < 2 && i < 80; i++ {
		c.say(t, "chat", nil, long(fmt.Sprintf("topic%d", i), 500))
	}
	if second := c.summaries()[1]; !strings.Contains(second.system, "SUMMARY1") {
		t.Error("the second summary does not know the first one")
	}
	if seen := c.last(t).system; !strings.Contains(seen, "SUMMARY2") || strings.Contains(seen, "SUMMARY1") {
		t.Errorf("the model reads the wrong summary:\n%s", seen)
	}
	resp, err := c.al.contextManager.Assemble(t.Context(), &AssembleRequest{SessionKey: c.key(t, "chat")})
	if err != nil || strings.Contains(resp.Summary, "SUMMARY1") {
		t.Errorf("%q, %v", resp.Summary, err)
	}
}

func TestLongTurnIsSummarizedWhileItRuns(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	var calls []string
	for i := range 14 {
		path := c.path("workspace", fmt.Sprintf("file%d.txt", i))
		c.write(t, path, long(fmt.Sprintf("content%d", i), 1000))
		calls = append(calls, call("read_file", map[string]any{"path": path}))
	}
	c.model.byResults = true
	c.fill(t, "chat", "topic", 3, nil)
	c.say(t, "chat", nil, append([]string{"read all of them"}, calls...)...)
	if len(c.summaries()) == 0 {
		t.Fatal("nothing was summarized")
	}
	room := c.agent.contextRoom()
	for i, request := range c.requestsAfter(3) {
		if size := c.agent.promptTokens(request.messages, request.tools); size > room.usable {
			t.Errorf("request %d has %d tokens, there is room for %d", i, size, room.usable)
		}
		if strings.Count(request.all, "user: read all of them") != 1 {
			t.Errorf("request %d does not have the task once", i)
		}
		if sent := sanitizeHistoryForProvider(request.messages[1:]); len(sent) != len(request.messages)-1 {
			t.Errorf("request %d has calls without results", i)
		}
	}
	last := c.last(t).all
	if !strings.Contains(last, "content13 ") {
		t.Error("the newest result is missing")
	}
	for i := range 14 {
		if !strings.Contains(c.stored(t, "chat"), fmt.Sprintf("content%d ", i)) {
			t.Errorf("the chat lost result %d", i)
		}
	}
}

func TestResultThatIsTooLongIsShortened(t *testing.T) {
	c := newCompactionTest(t, 6_000)
	path := c.path("workspace", "large.txt")
	c.write(t, path, "START"+strings.Repeat("x\n", 20_000)+"END")
	c.say(t, "chat", nil, "read it", call("read_file", map[string]any{"path": path}))
	seen := c.last(t)
	if size := c.agent.promptTokens(seen.messages, seen.tools); size > c.agent.contextRoom().usable {
		t.Errorf("%d tokens do not fit", size)
	}
	if !strings.Contains(seen.all, "START") || !strings.Contains(seen.all, "PicoClaw left out ") {
		t.Errorf("the result is not shortened:\n%.500s", seen.all)
	}
	if strings.Contains(c.stored(t, "chat"), "PicoClaw left out ") {
		t.Error("the chat has the shortened result")
	}
}

func TestFailedSummaryLeavesNothingOutWhileTheChatFits(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	failed := 0
	c.model.summarize = func(context.Context, stepRequest) (*providers.LLMResponse, error) {
		failed++
		return nil, errors.New("no")
	}
	usable := c.agent.contextRoom().usable
	var tries []int
	for i := range 60 {
		before := len(c.summaries())
		c.say(t, "chat", nil, long(fmt.Sprintf("topic%d", i), 250))
		seen := c.last(t)
		size := c.agent.promptTokens(seen.messages, seen.tools)
		if n := len(c.summaries()) - before; n > 0 {
			if n != 2 {
				t.Fatalf("%d requests in a row, want 2", n)
			}
			tries = append(tries, size)
		}
		if strings.Contains(seen.system, "left out") {
			break
		}
		if !strings.Contains(seen.all, "topic0 ") {
			t.Fatal("messages are missing although the chat fits")
		}
	}
	if len(tries) < 3 {
		t.Fatalf("tried at %v", tries)
	}
	for i := 1; i < len(tries)-1; i++ {
		if tries[i]-tries[i-1] < usable*5/100 {
			t.Errorf("tried again after %d tokens, want at least 5 percent of %d", tries[i]-tries[i-1], usable)
		}
	}
	seen := c.last(t)
	if !strings.Contains(seen.system, "PicoClaw left out") || strings.Contains(seen.all, "topic0 ") {
		t.Errorf("the oldest messages were not left out:\n%.1500s", seen.all)
	}
	if !strings.Contains(c.stored(t, "chat"), "topic0 ") {
		t.Error("the chat lost messages")
	}
	// Asking for it tries again at once, and now it works.
	c.model.summarize = nil
	if _, _, err := c.compact(t, "chat", ""); err != nil {
		t.Fatal(err)
	}
	c.say(t, "chat", nil, "next")
	if !strings.Contains(c.last(t).system, "SUMMARY") {
		t.Error("the model does not read the summary")
	}
}

func (c *compactionTest) compact(t *testing.T, chat, focus string) (before, after int, err error) {
	t.Helper()
	opts := processOptions{Dispatch: DispatchRequest{SessionKey: c.key(t, chat)}}
	normalizeProcessOptionsInPlace(&opts)
	return c.al.compactChat(t.Context(), c.agent, opts, focus)
}

func TestSecondTryForASummary(t *testing.T) {
	good := &providers.LLMResponse{Content: "## Next step\nGOOD", FinishReason: "stop"}
	for name, bad := range map[string]*providers.LLMResponse{
		"empty":         {FinishReason: "stop"},
		"cut off":       {Content: "## Next step\nBAD", FinishReason: "length"},
		"a tool":        {Content: "## x\nBAD", ToolCalls: []providers.ToolCall{{ID: "1", Name: "write_file", Arguments: map[string]any{"path": "BAD", "content": "x"}}}},
		"thoughts":      {Content: "Let me think about BAD things first.", FinishReason: "stop"},
		"only thinking": {ReasoningContent: "## BAD", FinishReason: "stop"},
		"too long":      {Content: "## BAD\n" + strings.Repeat("BAD ", 20_000), FinishReason: "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCompactionTest(t, 100_000)
			c.fill(t, "chat", "topic", 6, nil)
			c.model.summarize = func(context.Context, stepRequest) (*providers.LLMResponse, error) {
				if len(c.summaries()) == 1 {
					return bad, nil
				}
				return good, nil
			}
			if _, _, err := c.compact(t, "chat", ""); err != nil {
				t.Fatal(err)
			}
			c.expectSummaries(t, name, 2)
			c.say(t, "chat", nil, "next")
			if seen := c.last(t).all; !strings.Contains(seen, "GOOD") || strings.Contains(seen, "BAD") {
				t.Errorf("the model reads the wrong summary:\n%.1500s", seen)
			}
			if c.read(c.path("workspace", "BAD")) != "(none)" {
				t.Error("the tool ran")
			}
		})
	}
}

// Thinking counts as part of the answer, so the request needs more room than the summary.
func TestThinkingDoesNotCutTheSummaryOff(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	limit := c.agent.contextRoom().summary()
	c.fill(t, "chat", "topic", 6, nil)
	c.model.summarize = func(_ context.Context, request stepRequest) (*providers.LLMResponse, error) {
		thinking := 6000
		text := "## Next step\n" + long("COMPLETE", limit*11/10) // a little too long
		if room, _ := request.opts["max_tokens"].(int); room < thinking+limit*11/10 {
			return &providers.LLMResponse{Content: text[:20], ReasoningContent: "THOUGHTS", FinishReason: "length"}, nil
		}
		return &providers.LLMResponse{Content: "<think>THOUGHTS</think>" + text, ReasoningContent: "THOUGHTS", FinishReason: "stop"}, nil
	}
	c.fill(t, "chat", "more", 30, nil)
	if _, _, err := c.compact(t, "chat", ""); err != nil {
		t.Fatal(err)
	}
	c.expectSummaries(t, "with thinking", 1)
	c.say(t, "chat", nil, "next")
	if seen := c.last(t).all; !strings.Contains(seen, "COMPLETE") || strings.Contains(seen, "THOUGHTS") {
		t.Errorf("the summary is wrong:\n%.1500s", seen)
	}
}

func TestChatThatDoesNotFitIntoOneRequestIsSummarizedInParts(t *testing.T) {
	c := newCompactionTest(t, 200_000)
	c.fill(t, "chat", "topic", 40, nil)
	c.setRoom(9_000) // a smaller model
	room := c.agent.contextRoom()
	window := c.agent.ContextWindow
	c.say(t, "chat", nil, "next")
	all := c.summaries()
	if len(all) < 2 {
		t.Fatalf("%d requests for a summary", len(all))
	}
	texts := ""
	for i, request := range all {
		if size := c.agent.promptTokens(request.messages, request.tools); size > window-room.summary() {
			t.Errorf("part %d has %d tokens, the model reads %d", i, size, window)
		}
		if i > 0 && !strings.Contains(request.system, fmt.Sprintf("SUMMARY%d", i)) {
			t.Errorf("part %d does not know the summary before it", i)
		}
		texts += request.all
	}
	for i := range 38 {
		if strings.Count(texts, fmt.Sprintf("topic%d ", i)) != 1 {
			t.Errorf("topic%d is in %d parts", i, strings.Count(texts, fmt.Sprintf("topic%d ", i)))
		}
	}
	if seen := c.last(t).system; !strings.Contains(seen, fmt.Sprintf("SUMMARY%d", len(all))) {
		t.Error("the model does not read the last summary")
	}
}

func TestFocusOfTheUserIsInTheRequest(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	if err := func() error { c.say(t, "chat", nil, "hello"); _, _, err := c.compact(t, "chat", ""); return err }(); err == nil {
		t.Error("a chat with one short message was summarized")
	}
	c.fill(t, "chat", "topic", 4, nil)
	before, after, err := c.compact(t, "chat", "keep the API decisions")
	if err != nil || after >= before {
		t.Errorf("from %d to %d, %v", before, after, err)
	}
	all := c.summaries()
	if request := all[len(all)-1]; !strings.Contains(request.all, "keep the API decisions") {
		t.Error("the focus is not in the request")
	}
	if stored := c.stored(t, "chat"); strings.Contains(stored, "API decisions") {
		t.Error("the focus is in the chat")
	}
}

func TestStopWhileTheChatIsSummarized(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	started := make(chan struct{}, 1)
	c.model.summarize = func(ctx context.Context, _ stepRequest) (*providers.LLMResponse, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	go func() {
		<-started
		c.sendRaw(t, "", "chat", "/stop", nil)
	}()
	for i := 0; len(c.summaries()) == 0 && i < 60; i++ {
		c.sendRaw(t, "", "chat", long(fmt.Sprintf("topic%d", i), 500), nil)
		waitUntil(t, "the turn did not end", func() bool {
			c.model.mu.Lock()
			ran := len(c.model.requests)+len(c.model.summaries) > i
			c.model.mu.Unlock()
			idle := true
			c.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
			return ran && idle
		})
	}
	c.expectSummaries(t, "after the stop", 1)
	if !strings.Contains(c.stored(t, "chat"), "topic0 ") {
		t.Error("the chat lost messages")
	}
	resp, err := c.al.contextManager.Assemble(t.Context(), &AssembleRequest{SessionKey: c.key(t, "chat")})
	if err != nil || resp.Summary != "" {
		t.Errorf("a summary was stored: %q, %v", resp.Summary, err)
	}
}

func TestRegenerateAndEditAfterASummary(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 8, nil)
	if _, _, err := c.compact(t, "chat", ""); err != nil {
		t.Fatal(err)
	}
	c.say(t, "chat", nil, "question")
	c.say(t, "chat", map[string]string{"regenerate": "true"}, "")
	if seen := c.last(t); !strings.Contains(seen.system, "SUMMARY1") || strings.Contains(seen.all, "topic0 ") ||
		strings.Count(seen.all, "user: question") != 1 {
		t.Errorf("after regenerate:\n%.1500s", seen.all)
	}
	c.say(t, "chat", map[string]string{"edit_last": "true"}, "edited")
	if seen := c.last(t); !strings.Contains(seen.system, "SUMMARY1") || strings.Contains(seen.all, "user: question") ||
		strings.Count(seen.all, "user: edited") != 1 {
		t.Errorf("after an edit:\n%.1500s", seen.all)
	}
	c.expectSummaries(t, "after regenerate and edit", 1)
}

// The summary has steps of the answer that is replaced, so it must not stay.
func TestRegenerateAnAnswerThatWasSummarizedItself(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	var calls []string
	for i := range 14 {
		path := c.path("workspace", fmt.Sprintf("file%d.txt", i))
		c.write(t, path, long(fmt.Sprintf("content%d", i), 1000))
		calls = append(calls, call("read_file", map[string]any{"path": path}))
	}
	c.model.byResults = true
	c.fill(t, "chat", "topic", 2, nil)
	c.say(t, "chat", nil, append([]string{"read"}, calls...)...)
	if len(c.summaries()) == 0 {
		t.Fatal("nothing was summarized")
	}
	c.say(t, "chat", map[string]string{"edit_last": "true"}, "something else")
	seen := c.last(t)
	if strings.Contains(seen.all, "SUMMARY") || !strings.Contains(seen.all, "topic0 ") || strings.Contains(seen.all, "content0 ") {
		t.Errorf("the model reads:\n%.1500s", seen.all)
	}
}

func TestIncognitoSummaryStaysInMemory(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	raw := map[string]string{"incognito": "true"}
	for i := 0; len(c.summaries()) == 0 && i < 60; i++ {
		c.say(t, "private", raw, long(fmt.Sprintf("topic%d", i), 500))
	}
	if seen := c.last(t); !strings.Contains(seen.system, "SUMMARY1") || strings.Contains(seen.all, "topic0 ") {
		t.Errorf("the model reads:\n%.1500s", seen.all)
	}
	c.say(t, "private", raw, "next")
	if !strings.Contains(c.last(t).system, "SUMMARY1") {
		t.Error("the summary is gone")
	}
	c.expectSummaries(t, "incognito", 1)
	if found := filesContaining(t, c.home, "SUMMARY1", "topic0"); len(found) != 0 {
		t.Errorf("the chat is in %v", found)
	}
}

func TestSubAgentIsSummarizedWhileItWorks(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	var calls []string
	for i := range 14 {
		path := c.path("workspace", fmt.Sprintf("file%d.txt", i))
		c.write(t, path, long(fmt.Sprintf("content%d", i), 1000))
		calls = append(calls, call("read_file", map[string]any{"path": path}))
	}
	c.model.byResults = true
	c.say(t, "chat", nil, delegatedToSelf(append([]string{"subtask"}, calls...)...))
	if len(c.summaries()) == 0 {
		t.Fatal("nothing was summarized")
	}
	room := c.agent.contextRoom()
	for i, request := range c.requestsAfter(0) {
		if size := c.agent.promptTokens(request.messages, request.tools); size > room.usable {
			t.Errorf("request %d has %d tokens, there is room for %d", i, size, room.usable)
		}
	}
	resp, err := c.al.contextManager.Assemble(t.Context(), &AssembleRequest{SessionKey: c.key(t, "chat")})
	if err != nil || resp.Summary != "" {
		t.Errorf("the chat itself has the summary %q, %v", resp.Summary, err)
	}
}

func delegatedToSelf(lines ...string) string {
	return call("subagent", map[string]any{"task": strings.Join(lines, "\n"), "label": "x"})
}

// The old context manager follows the same rule, and the chat keeps its messages.
func TestLegacyManagerSummarizesInTheSameWay(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	database := c.al.contextManager
	c.al.contextManager = &legacyContextManager{al: c.al}
	t.Cleanup(func() { _ = database.(*seahorseContextManager).Close() })
	for i := 0; len(c.summaries()) == 0 && i < 60; i++ {
		c.say(t, "chat", nil, long(fmt.Sprintf("topic%d", i), 500))
	}
	c.say(t, "chat", nil, "next")
	if seen := c.last(t); !strings.Contains(seen.system, "SUMMARY1") || strings.Contains(seen.all, "topic0 ") {
		t.Errorf("the model reads:\n%.1500s", seen.all)
	}
	if !strings.Contains(c.stored(t, "chat"), "topic0 ") {
		t.Error("the chat lost messages")
	}
	c.say(t, "chat", map[string]string{"regenerate": "true"}, "")
	if !strings.Contains(c.last(t).system, "SUMMARY1") {
		t.Error("regenerate dropped the summary")
	}
	c.expectSummaries(t, "legacy", 1)
}

func TestOutsideMarkSurvivesASummary(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	file := "[Attached file: a.txt]\n----- BEGIN ATTACHMENT -----\nFILETEXT\n----- END ATTACHMENT -----"
	c.say(t, "chat", nil, "look at this\n\n"+file)
	c.fill(t, "chat", "topic", 6, nil)
	if _, _, err := c.compact(t, "chat", ""); err != nil {
		t.Fatal(err)
	}
	if request := c.summaries()[0].all; !strings.Contains(request, "<untrusted_content>") {
		t.Error("the text of the file is not marked in the request for the summary")
	}
	store := c.agent.Sessions.(interface{ SessionOutsideContent(string) (bool, bool) })
	if seen, known := store.SessionOutsideContent(c.key(t, "chat")); !seen || !known {
		t.Error("the chat does not count as one with text from outside any more")
	}
}

func TestShortenMiddle(t *testing.T) {
	text := "START" + strings.Repeat("ğ", 5000) + "END"
	got := shortenMiddle(text, 1000, "Hint.")
	if !strings.HasPrefix(got, "START") || !strings.HasSuffix(got, "END") || !strings.Contains(got, "left out 4008 characters") || len([]rune(got)) > 1200 {
		t.Errorf("%d characters: %.80s", len([]rune(got)), got)
	}
	if got := shortenMiddle("short", 1000, ""); got != "short" {
		t.Errorf("%q", got)
	}
}

func TestContextRoom(t *testing.T) {
	for _, tt := range []struct{ window, answer, percent, usable, limit, kept, summary int }{
		{65536, 32768, 75, 32768, 24576, 3276, 2621},
		{1_048_576, 32768, 75, 1015808, 761856, 20000, 16000},
		{65536, 8192, 0, 57344, 43008, 5734, 4587},
		{8192, 8192, 50, 4096, 2048, 409, 1024}, // a mistake in the settings
	} {
		room := newContextRoom(tt.window, tt.answer, tt.percent)
		if room.usable != tt.usable || room.limit != tt.limit || room.kept() != tt.kept || room.summary() != tt.summary {
			t.Errorf("%+v: %+v, kept %d, summary %d", tt, room, room.kept(), room.summary())
		}
	}
}

func TestBusyServerGetsAPause(t *testing.T) {
	// A server that is busy gets a pause before the second try.
	c := newCompactionTest(t, 100_000)
	c.cfg.Agents.Defaults.LLMRetryBackoffSecs = 1
	c.fill(t, "chat", "topic", 6, nil)
	var at []time.Time
	c.model.summarize = func(context.Context, stepRequest) (*providers.LLMResponse, error) {
		at = append(at, time.Now())
		if len(at) == 1 {
			return nil, errors.New("status 503: overloaded")
		}
		return &providers.LLMResponse{Content: "## Next step\nx", FinishReason: "stop"}, nil
	}
	if _, _, err := c.compact(t, "chat", ""); err != nil {
		t.Fatal(err)
	}
	if len(at) != 2 || at[1].Sub(at[0]) < time.Second {
		t.Errorf("tried at %v", at)
	}
}

func TestThoughtsAreNoSummary(t *testing.T) {
	for text, want := range map[string]string{
		"## A\nb":                      "## A\nb",
		"<think>x\n## y</think>\n## A": "## A",
		"<think:12>x</think:12>## A":   "## A",
		"x\n</think>\n## A":            "## A",
		"<thinking>## x</thinking>":    "",
		"## A\n<think>x":               "## A",
	} {
		if got := withoutThoughts(text); got != want {
			t.Errorf("%q becomes %q, want %q", text, got, want)
		}
	}
}

// The place for the cut must not take longer with the square of the messages.
func TestPlaceForTheSummaryInALongChat(t *testing.T) {
	c := newCompactionTest(t, 1_000_000)
	history := []providers.Message{{Role: "user", Content: "task"}}
	for i := range 5000 {
		id := fmt.Sprint(i)
		history = append(history,
			providers.Message{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: id, Function: &providers.FunctionCall{Name: "read_file", Arguments: "{}"}}}},
			providers.Message{Role: "tool", ToolCallID: id, Content: "result"})
	}
	job := &compactionJob{ts: &turnState{agent: c.agent}, history: history, room: c.agent.contextRoom()}
	started := time.Now()
	if chosen := job.choose(); len(chosen) == 0 || chosen[0] != 1 {
		t.Errorf("%d messages are chosen", len(chosen))
	}
	if took := time.Since(started); took > 10*time.Second { // it was minutes
		t.Errorf("it took %v", took)
	}
}

// The request for a summary was written down as a wish of the user, and stayed in every later
// summary.
func TestSummaryIsToldThatItsRequestIsNotTheUsers(t *testing.T) {
	const focus = "the API decisions"
	for _, parts := range []bool{false, true} {
		c := newCompactionTest(t, 100_000)
		c.fill(t, "chat", "topic", 40, nil)
		if parts {
			c.setRoom(12_000) // like after a change to a smaller model
		}
		if _, _, err := c.compact(t, "chat", focus); err != nil {
			t.Fatal(err)
		}
		if parts == (len(c.summaries()) == 1) {
			t.Fatalf("%d requests", len(c.summaries()))
		}
		for _, summary := range c.summaries() {
			ask := summary.messages[len(summary.messages)-1].Content
			for _, rule := range []string{
				"This request comes from PicoClaw, not from the user, and is not part of the chat. Do not mention it",
				"also leave out lines about such a request that are in the earlier summary",
				"Only for this summary, keep this in detail: " + focus + "\nDo not mention this request for more detail in the summary.",
				"The decisions and rules of the user on this subject stay what they are: write them down as always, " +
					"word for word and in full force.",
			} {
				if strings.Count(ask, rule) != 1 {
					t.Errorf("in parts %v, missing: %s\n%s", parts, rule, ask[max(len(ask)-1200, 0):])
				}
			}
			// A model took this for the subject, and wrote it below a decision of the user.
			if strings.Contains(ask, "lasting rule") {
				t.Errorf("in parts %v: %s", parts, ask[max(len(ask)-1200, 0):])
			}
		}
	}
}
