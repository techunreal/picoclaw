package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
	"github.com/sipeed/picoclaw/pkg/session"
)

// A reminder runs in a session of its own, but it keeps the address of the chat that it
// answers to. The chat must not be mistaken for it.
func TestReminderRunDoesNotHideItsChat(t *testing.T) {
	e := newDeletionEnv(t)
	e.addChat("main", "chat", "the real chat")
	e.addSession("main", session.CronRunPrefix("abc")+"1", &session.SessionScope{
		Version: session.ScopeVersionV1, AgentID: "main", Channel: "pico",
		Dimensions: []string{"chat"}, Values: map[string]string{"chat": "direct:pico:chat"},
	}, "the reminder")

	for _, path := range []string{"/api/sessions", "/api/sessions/chat"} {
		rec := e.request(http.MethodGet, path, "")
		if body := rec.Body.String(); !strings.Contains(body, "the real chat") || strings.Contains(body, "the reminder") {
			t.Errorf("%s shows the reminder instead of the chat: %s", path, body)
		}
	}
	title := e.request(http.MethodPatch, "/api/sessions/chat", `{"title":"renamed"}`)
	if title.Code != http.StatusOK || !strings.Contains(e.request(http.MethodGet, "/api/sessions", "").Body.String(), "renamed") {
		t.Errorf("rename changed the wrong session: %d", title.Code)
	}
}

// What the runtime wrote for the model is not shown as if the user had written it. A
// background result was displayed when it arrived, so it stays after a reload.
func TestHistoryHidesRuntimeMessages(t *testing.T) {
	user := func(content, origin string) providers.Message {
		return providers.Message{Role: "user", Content: content, Origin: origin}
	}
	history := []providers.Message{
		user("a real question", ""),
		{Role: "assistant", Content: "started"},
		user(protocoltypes.BackgroundResultText("spawn", "", "found [1] it"), protocoltypes.OriginBackgroundResult),
		{Role: "assistant", Content: "it is done"},
		user("note for the model", protocoltypes.OriginRuntime),
		user("[SubTurn Result] from an older version", ""),
		user("[System: async:spawn] an older result", ""),
		user("[System] is a normal text", ""),
	}
	var got []string
	for _, msg := range detailSessionMessages(history, 100) {
		got = append(got, msg.Role+": "+msg.Content)
	}
	want := "user: a real question|assistant: started|assistant: found [1] it|assistant: it is done|assistant: an older result|user: [System] is a normal text"
	if joined := strings.Join(got, "|"); joined != want {
		t.Errorf("history = %s\nwant      %s", joined, want)
	}
}
