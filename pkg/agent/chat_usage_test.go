//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/seahorse"
)

func pageOf(chat string) bus.InboundContext {
	return bus.InboundContext{Channel: "pico", ChatID: "pico:" + chat, ChatType: "direct", SenderID: "pico:" + chat}
}

// A page that is opened again shows the meter as the last answer left it.
func TestOpenedChatHasItsMeter(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	ask := func(chat string) *bus.ContextUsage { return c.al.bus.(*bus.MessageBus).ContextUsageOf(pageOf(chat)) }
	c.fill(t, "chat", "topic", 6, nil)
	want := c.al.contextUsage(c.agent, c.key(t, "chat"))
	if got := ask("chat"); got == nil || *got != *want || got.UsedTokens < 3000 {
		t.Errorf("the meter says %+v, want %+v", got, want)
	}
	if _, _, err := c.compact(t, "chat", ""); err != nil {
		t.Fatal(err)
	}
	if got := ask("chat"); got == nil || got.UsedTokens > want.UsedTokens-1500 {
		t.Errorf("after a summary the meter says %+v, before %+v", got, want)
	}

	// Only looking at a new chat must not create anything.
	sessions := slices.Clone(c.agent.Sessions.ListSessions())
	for _, chat := range []string{"new", "incognito-new"} {
		if got := ask(chat); got != nil {
			t.Errorf("%s: %+v", chat, got)
		}
	}
	if now := c.agent.Sessions.ListSessions(); len(now) != len(sessions) {
		t.Errorf("sessions = %v, before %v", now, sessions)
	}
}

func TestOpenedIncognitoChatHasItsMeterFromMemory(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "incognito-1", "secret", 3, map[string]string{"incognito": "true"})
	got := c.al.bus.(*bus.MessageBus).ContextUsageOf(pageOf("incognito-1"))
	if got == nil || got.HistoryTokens < 1200 {
		t.Errorf("the meter says %+v", got)
	}
	path := c.path("workspace", "sessions", seahorse.DatabaseFile)
	for _, file := range []string{path, path + "-wal"} {
		if strings.Contains(c.read(file), "secret0") {
			t.Errorf("%s has the text of the chat", file)
		}
	}
}

// The size of the context can be found after the answer was sent.
func TestPagesHearAboutAContextThatWasFound(t *testing.T) {
	h := newHomeServer(t)
	c := newGuessTest(t, h, nil)
	page := c.openPage()
	c.sendRaw(t, "", "chat", "hold", nil)
	<-c.model.started
	h.start(t, windowOf50k)
	close(c.model.release)
	waitUntil(t, "the page does not know the size", func() bool {
		page.mu.Lock()
		defer page.mu.Unlock()
		return page.usage != nil && page.usage.TotalTokens == 50_000
	})
	c.waitQuiet(t, 1)
}
