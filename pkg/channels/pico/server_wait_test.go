package pico

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/channels"
)

var _ channels.ServerWaitCapable = (*PicoChannel)(nil)

func TestPagesShowThatTheServerIsBusy(t *testing.T) {
	_, ch, dial := startTurnStateChannel(t)
	page := dial()
	readPico(t, page) // the turn state
	ch.TurnStarted("pico:s1")
	readPico(t, page)
	ch.ServerWait("pico:s1", "") // nothing new
	ch.ServerWait("pico:s1", "busy")
	if msg := readPico(t, page); msg.Type != TypeServerWait || msg.Payload["reason"] != "busy" {
		t.Errorf("the page gets %+v", msg)
	}

	late := dial()
	readPico(t, late)
	if msg := readPico(t, late); msg.Type != TypeServerWait || msg.Payload["reason"] != "busy" {
		t.Errorf("a new page gets %+v", msg)
	}

	ch.ServerWait("pico:s1", "")
	if msg := readPico(t, page); msg.Type != TypeServerWait || msg.Payload["reason"] != "" {
		t.Errorf("the page gets %+v", msg)
	}
	ch.ServerWait("pico:s1", "busy")
	ch.TurnEnded("pico:s1") // whatever happened to the turn
	after := dial()
	if msg := readPico(t, after); msg.Type != TypeTurnState {
		t.Errorf("a page after the turn gets %+v", msg)
	}
	expectNothingMore(t, after)
}
