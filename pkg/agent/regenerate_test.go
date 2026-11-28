package agent

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

func TestRegenerateRequested(t *testing.T) {
	if regenerateRequested(processOptions{}) {
		t.Fatal("empty options must not regenerate")
	}
	opts := processOptions{Dispatch: DispatchRequest{InboundContext: &bus.InboundContext{
		Raw: map[string]string{"regenerate": "true"},
	}}}
	if !regenerateRequested(opts) {
		t.Fatal("regenerate flag was not detected")
	}
}

func TestEditLastRequested(t *testing.T) {
	opts := processOptions{Dispatch: DispatchRequest{InboundContext: &bus.InboundContext{
		Raw: map[string]string{"edit_last": "true"},
	}}}
	if !editLastRequested(opts) {
		t.Fatal("edit_last flag was not detected")
	}
	if editLastRequested(processOptions{}) {
		t.Fatal("empty options must not edit")
	}
}

func TestPrepareRewindEditReplacesTextAndMedia(t *testing.T) {
	store := session.NewSessionManager(t.TempDir())
	key := "edit-test"
	store.AddFullMessage(key, providers.Message{Role: "user", Content: "old", Media: []string{"media://old"}})
	store.AddFullMessage(key, providers.Message{Role: "assistant", Content: "old answer"})
	store.AddFullMessage(key, providers.Message{Role: "user", Content: "second", Media: []string{"media://old2"}})
	store.AddFullMessage(key, providers.Message{Role: "assistant", Content: "bad answer"})

	ts := &turnState{
		session:    store,
		sessionKey: key,
		opts: processOptions{
			Media: []string{"media://new"},
			Dispatch: DispatchRequest{InboundContext: &bus.InboundContext{
				Raw: map[string]string{"edit_last": "true"},
			}},
		},
	}
	prefix, ok := ts.prepareRewind("edited text", true)
	if !ok {
		t.Fatal("prepareRewind returned false")
	}
	if len(prefix) != 2 {
		t.Fatalf("prefix = %#v", prefix)
	}
	if ts.userMessage != "edited text" {
		t.Fatalf("userMessage = %q", ts.userMessage)
	}
	if len(ts.media) != 1 || ts.media[0] != "media://new" {
		t.Fatalf("media = %#v", ts.media)
	}
	if saved := store.GetHistory(key); len(saved) != 2 {
		t.Fatalf("saved history = %#v", saved)
	}
}

func TestPrepareRegenerateRewindsToLastUser(t *testing.T) {
	store := session.NewSessionManager(t.TempDir())
	key := "regenerate-test"
	store.AddMessage(key, "user", "first")
	store.AddMessage(key, "assistant", "first answer")
	store.AddFullMessage(key, providers.Message{Role: "user", Content: "second"})
	store.AddFullMessage(key, providers.Message{Role: "assistant", Content: "bad tool text"})

	ts := &turnState{
		session:    store,
		sessionKey: key,
		opts: processOptions{Dispatch: DispatchRequest{InboundContext: &bus.InboundContext{
			Raw: map[string]string{"regenerate": "true"},
		}}},
	}
	prefix, ok := ts.prepareRewind("", false)
	if !ok {
		t.Fatal("prepareRewind returned false")
	}
	if len(prefix) != 2 || prefix[0].Content != "first" || prefix[1].Content != "first answer" {
		t.Fatalf("prefix = %#v", prefix)
	}
	if ts.userMessage != "second" {
		t.Fatalf("userMessage = %q, want second", ts.userMessage)
	}
	saved := store.GetHistory(key)
	if len(saved) != 2 || saved[0].Content != "first" || saved[1].Content != "first answer" {
		t.Fatalf("saved history = %#v", saved)
	}
}
