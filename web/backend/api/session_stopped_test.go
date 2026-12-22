package api

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestStoppedAnswersSurviveReload(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	dir := sessionsTestDir(t, configPath)
	store, err := memory.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := legacyPicoSessionPrefix + "stopped"
	for _, msg := range []providers.Message{
		{Role: "user", Content: "one"},
		{Role: "assistant", Content: "Half", Stopped: true},
		{Role: "user", Content: "two"},
		{Role: "assistant", ReasoningContent: "think", Stopped: true},
		{Role: "user", Content: "three"},
		{Role: "assistant", Stopped: true},
	} {
		if err := store.AddFullMessage(nil, key, msg); err != nil {
			t.Fatal(err)
		}
	}
	sess, err := NewHandler(configPath).readJSONLSession(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, msg := range detailSessionMessages(sess.Messages, 0) {
		line := msg.Role + ":" + msg.Kind + ":" + msg.Content
		if msg.Stopped {
			line += ":stopped"
		}
		got = append(got, line)
	}
	want := []string{
		"user::one", "assistant::Half:stopped",
		"user::two", "assistant:thought:think", "assistant:::stopped",
		"user::three", "assistant:::stopped",
	}
	if len(got) != len(want) {
		t.Fatalf("messages = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("message %d = %q, want %q", i, got[i], want[i])
		}
	}
}
