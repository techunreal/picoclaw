package api

import (
	"net/http"
	"strings"
	"testing"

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
