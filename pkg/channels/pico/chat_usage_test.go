package pico

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
)

var _ channels.ContextUsageCapable = (*PicoChannel)(nil)

func TestNewPageGetsTheMeterOfItsChat(t *testing.T) {
	msgBus, ch, dial := startChannel(t)
	var asked []bus.InboundContext
	msgBus.SetContextUsageSource(func(chat bus.InboundContext) *bus.ContextUsage {
		asked = append(asked, chat)
		if chat.ChatID != "pico:s1" {
			return nil
		}
		return &bus.ContextUsage{UsedTokens: 7, TotalTokens: 9}
	})
	expectUsage := func(msg PicoMessage, unlessKnown bool) {
		t.Helper()
		usage, _ := msg.Payload["context_usage"].(map[string]any)
		if msg.Type != TypeContextUsage || usage["used_tokens"] != 7.0 || (msg.Payload["unless_known"] == true) != unlessKnown {
			t.Errorf("the page gets %+v", msg)
		}
	}
	page := dial("session_id=s1&agent=research")
	readPico(t, page) // the turn state
	expectUsage(readPico(t, page), false)
	if asked[0].AgentID != "research" || asked[0].Channel != "pico" || asked[0].ChatType != "direct" {
		t.Errorf("asked for %+v", asked[0])
	}

	// During an answer a newer value may have come already.
	ch.TurnStarted("pico:s1")
	readPico(t, page)
	late := dial("session_id=s1")
	readPico(t, late)
	expectUsage(readPico(t, late), true)

	empty := dial("session_id=new")
	readPico(t, empty)
	expectNothingMore(t, empty)

	ch.ContextUsageChanged("pico:s1", &bus.ContextUsage{UsedTokens: 7, TotalTokens: 10})
	expectUsage(readPico(t, page), false)
}
