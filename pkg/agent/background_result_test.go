//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
)

const backgroundText = "BACKGROUNDTEXT"

// helperTool returns at once and delivers its result when the test says so.
type helperTool struct {
	toolLimitTestTool
	callback chan tools.AsyncCallback
}

func (h *helperTool) Name() string { return "helper" }

func (h *helperTool) ExecuteAsync(_ context.Context, _ map[string]any, callback tools.AsyncCallback) *tools.ToolResult {
	h.callback <- callback
	return tools.AsyncResult("started")
}

func (f *forgetTest) addHelper(agentID string) *helperTool {
	helper := &helperTool{callback: make(chan tools.AsyncCallback, 4)}
	agent, _ := f.al.GetRegistry().GetAgent(agentID)
	agent.Tools.Register(helper)
	return helper
}

func (f *forgetTest) sendRaw(t *testing.T, agentID, chat, text string, raw map[string]string) {
	t.Helper()
	if err := f.al.bus.PublishInbound(context.Background(), bus.InboundMessage{
		Context: bus.InboundContext{
			Channel: "pico", ChatID: "pico:" + chat, ChatType: "direct", SenderID: "pico:" + chat, AgentID: agentID, Raw: raw,
		},
		Content: text,
	}); err != nil {
		t.Fatal(err)
	}
}

// lastRequest joins what the model saw last.
func (f *forgetTest) lastRequest() string {
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	var all []string
	for _, msg := range f.provider.requests[len(f.provider.requests)-1] {
		all = append(all, msg.Role+": "+msg.Content)
	}
	return strings.Join(all, "\n")
}

func sessionTexts(messages []providers.Message) string {
	var all []string
	for _, msg := range messages {
		all = append(all, msg.Role+": "+msg.Content)
	}
	return strings.Join(all, "\n")
}

func TestBackgroundResultGoesToTheChatThatStartedIt(t *testing.T) {
	f := newForgetTest(t)
	helper := f.addHelper("research")
	f.send(t, "", "other", "hello")
	f.send(t, "research", "chat", "use helper")
	callback := <-helper.callback
	f.waitIdle(t, 3)

	callback(context.Background(), tools.NewToolResult(backgroundText))
	f.waitIdle(t, 4)

	chat := f.chat("chat")
	if len(chat) != 1 || chat[0].AgentID() != "research" {
		t.Fatalf("chat = %+v", chat)
	}
	research, _ := f.al.GetRegistry().GetAgent("research")
	history := research.Sessions.GetHistory(chat[0].Meta.Key)
	if len(history) < 2 || !strings.Contains(history[len(history)-2].Content, backgroundText) ||
		history[len(history)-1].Role != "assistant" {
		t.Errorf("the result and the answer to it are not in the chat:\n%s", sessionTexts(history))
	}
	if text := history[len(history)-2].Content; !strings.Contains(text, `with the "helper" tool`) || strings.Contains(text, "System") {
		t.Errorf("the model reads %q", text)
	}
	if !history[len(history)-2].IsSynthetic() || history[0].IsSynthetic() {
		t.Error("the result looks like a message of the user, or the other way round")
	}
	if !strings.Contains(string(research.Sessions.(session.MetadataAwareSessionStore).GetSessionScope(chat[0].Meta.Key).AgentID), "research") {
		t.Error("the result overwrote the metadata of the chat")
	}
	for _, dir := range f.dirs() {
		for _, found := range filesContaining(t, dir, backgroundText) {
			if !strings.Contains(found, chat[0].Base) && !strings.Contains(found, "seahorse.db") {
				t.Errorf("the result is also stored in %s", found)
			}
		}
	}

	f.send(t, "research", "chat", "what did it find?")
	f.waitIdle(t, 5)
	if seen := f.lastRequest(); !strings.Contains(seen, backgroundText) {
		t.Errorf("the agent does not see the result in the next turn:\n%s", seen)
	}
	f.send(t, "", "other", "what did it find?")
	f.waitIdle(t, 6)
	if seen := f.lastRequest(); strings.Contains(seen, backgroundText) {
		t.Error("another chat sees the result")
	}
}

func TestBackgroundResultJoinsARunningTurn(t *testing.T) {
	f := newForgetTest(t)
	helper := f.addHelper("main")
	f.send(t, "", "chat", "use helper")
	callback := <-helper.callback
	f.waitIdle(t, 2)
	f.send(t, "", "chat", "slow question")
	<-f.provider.started
	callback(context.Background(), tools.NewToolResult("/stop "+backgroundText))
	f.barrier(t)
	running := 0
	for _, turn := range f.al.ListActiveTurns() {
		if turn.ChatID == "pico:chat" {
			running++
		}
	}
	if running != 1 {
		t.Errorf("%d turns run in one chat, want 1", running)
	}
	close(f.provider.release)
	f.waitIdle(t, 4)
	if seen := f.lastRequest(); !strings.Contains(seen, "slow question") || !strings.Contains(seen, backgroundText) {
		t.Errorf("the running turn did not get the result:\n%s", seen)
	}
}

func TestBackgroundResultOfAnIncognitoChatStaysInMemory(t *testing.T) {
	f := newForgetTest(t)
	helper := f.addHelper("main")
	incognito := map[string]string{"incognito": "true"}
	f.sendRaw(t, "", "ghost", "use helper", incognito)
	callback := <-helper.callback
	f.waitIdle(t, 2)
	callback(context.Background(), tools.NewToolResult(backgroundText))
	f.waitIdle(t, 3)
	f.sendRaw(t, "", "ghost", "what did it find?", incognito)
	f.waitIdle(t, 4)
	if seen := f.lastRequest(); !strings.Contains(seen, backgroundText) {
		t.Errorf("the incognito chat does not see the result:\n%s", seen)
	}
	if found := filesContaining(t, f.home, backgroundText); len(found) > 0 {
		t.Errorf("the result is on disk: %v", found)
	}
}

func TestBackgroundResultOfADeletedChatIsDropped(t *testing.T) {
	f := newForgetTest(t)
	helper := f.addHelper("main")
	f.send(t, "", "gone", "use helper")
	callback := <-helper.callback
	f.waitIdle(t, 2)
	if err := f.deleteChat(t, "gone"); err != nil {
		t.Fatal(err)
	}
	callback(context.Background(), tools.NewToolResult(backgroundText))
	f.barrier(t)
	f.waitIdle(t, 2)
	if got := f.provider.requestCount(); got != 2 {
		t.Errorf("the model got %d requests, want 2", got)
	}
	if found := filesContaining(t, f.home, backgroundText); len(found) > 0 || len(f.chat("gone")) != 0 {
		t.Errorf("the deleted chat is back: %v", found)
	}
}
