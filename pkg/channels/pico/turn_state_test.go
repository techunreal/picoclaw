package pico

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

var _ channels.TurnStateCapable = (*PicoChannel)(nil)

func startTurnStateChannel(t *testing.T) (*bus.MessageBus, *PicoChannel, func() *websocket.Conn) {
	t.Helper()
	msgBus := bus.NewMessageBus()
	cfg := &config.PicoSettings{}
	cfg.SetToken("test-token")
	ch, err := NewPicoChannel(&config.Channel{Type: config.ChannelPico, Enabled: true}, cfg, msgBus)
	if err != nil {
		t.Fatalf("NewPicoChannel: %v", err)
	}
	if err := ch.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	server := httptest.NewServer(ch)
	t.Cleanup(func() {
		_ = ch.Stop(context.Background())
		server.Close()
	})
	dial := func() *websocket.Conn {
		t.Helper()
		url := "ws" + strings.TrimPrefix(server.URL, "http") + "/pico/ws?session_id=s1"
		conn, resp, err := websocket.DefaultDialer.Dial(url, map[string][]string{
			"Authorization": {"Bearer test-token"},
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		resp.Body.Close()
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	return msgBus, ch, dial
}

func readPico(t *testing.T, conn *websocket.Conn) PicoMessage {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var msg PicoMessage
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	return msg
}

func expectTurnState(t *testing.T, conn *websocket.Conn, active bool) {
	t.Helper()
	msg := readPico(t, conn)
	if msg.Type != TypeTurnState || msg.Payload[PayloadKeyActive] != active || msg.SessionID != "s1" {
		t.Fatalf("message = %+v, want turn.state active=%v", msg, active)
	}
}

func TestTurnState_SentOnConnectAndOnEveryChange(t *testing.T) {
	_, ch, dial := startTurnStateChannel(t)
	first := dial()
	expectTurnState(t, first, false)

	ch.TurnStarted("pico:s1")
	expectTurnState(t, first, true)

	// A second worker for the same chat overlaps; the chat stays active until
	// both are done.
	ch.TurnStarted("pico:s1")
	ch.TurnEnded("pico:s1")

	// The connection drops and a new one learns the current state.
	first.Close()
	second := dial()
	expectTurnState(t, second, true)
	ch.TurnEnded("pico:s1")
	expectTurnState(t, second, false)

	// The turn ends while nobody is connected.
	ch.TurnStarted("pico:s1")
	expectTurnState(t, second, true)
	second.Close()
	ch.TurnEnded("pico:s1")
	expectTurnState(t, dial(), false)
}

func TestRewindRequestIsRejectedWhileTurnIsActive(t *testing.T) {
	for _, flag := range []string{"regenerate", "edit_last"} {
		t.Run(flag, func(t *testing.T) {
			msgBus, ch, dial := startTurnStateChannel(t)
			conn := dial()
			expectTurnState(t, conn, false)
			ch.TurnStarted("pico:s1")
			expectTurnState(t, conn, true)

			send := func(id string, payload map[string]any) {
				t.Helper()
				if err := conn.WriteJSON(PicoMessage{Type: TypeMessageSend, ID: id, Payload: payload}); err != nil {
					t.Fatal(err)
				}
			}
			send("rewind-1", map[string]any{"content": "again", flag: true})
			msg := readPico(t, conn)
			if msg.Type != TypeError || msg.Payload["code"] != "turn_in_progress" ||
				msg.Payload["request_id"] != "rewind-1" {
				t.Fatalf("message = %+v, want turn_in_progress error", msg)
			}

			// A normal message still steers the running turn, and the rewind was not
			// forwarded before it.
			send("steer-1", map[string]any{"content": "steer"})
			select {
			case inbound := <-msgBus.InboundChan():
				if inbound.Content != "steer" {
					t.Fatalf("inbound = %+v", inbound)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("normal message was not forwarded")
			}

			ch.TurnEnded("pico:s1")
			send("rewind-2", map[string]any{"content": "again", flag: true})
			select {
			case inbound := <-msgBus.InboundChan():
				if inbound.Context.Raw[flag] != "true" {
					t.Fatalf("inbound = %+v", inbound)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("rewind after the turn was not forwarded")
			}
		})
	}
}

// A page that is reloaded during a turn sees at once what the turn has written so far.
func TestNewConnectionGetsTheRunningAnswer(t *testing.T) {
	_, ch, dial := startTurnStateChannel(t)
	ch.config.Streaming = config.StreamingConfig{Enabled: true, ThrottleSeconds: 60, MinGrowthChars: 1000}
	ctx := context.Background()
	first := dial()
	expectTurnState(t, first, false)
	ch.TurnStarted("pico:s1")
	stream, err := ch.BeginStream(ctx, "pico:s1")
	if err != nil {
		t.Fatal(err)
	}
	reasoning := stream.(bus.ReasoningStreamer)
	expectReplay := func(want ...string) {
		t.Helper()
		conn := dial()
		expectTurnState(t, conn, true)
		for _, text := range want {
			msg := readPico(t, conn)
			if msg.Type != TypeMessageCreate || msg.Payload[PayloadKeyContent] != text || msg.Payload["replay"] != true ||
				msg.Payload["message_id"] == "" || msg.SessionID != "s1" {
				t.Fatalf("message = %+v, want a replay of %q", msg, text)
			}
			if isThought := msg.Payload[PayloadKeyKind] == MessageKindThought; isThought != strings.HasPrefix(text, "think") {
				t.Errorf("%q: thought = %v", text, isThought)
			}
		}
		_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		var more PicoMessage
		if conn.ReadJSON(&more) == nil {
			t.Fatalf("unexpected message %+v", more)
		}
	}

	expectReplay() // nothing was written yet
	_ = reasoning.UpdateReasoning(ctx, "think")
	_ = reasoning.UpdateReasoning(ctx, "think harder") // held back by the throttle
	expectReplay("think harder")
	_ = reasoning.FinalizeReasoning(ctx, "think harder!")
	_ = stream.Update(ctx, "The")
	_ = stream.Update(ctx, "The answer")
	expectReplay("think harder!", "The answer")

	// The turn stores the answer only after its end.
	_ = stream.Finalize(ctx, "The answer.")
	expectReplay("think harder!", "The answer.")
	ch.TurnEnded("pico:s1")
	last := dial()
	expectTurnState(t, last, false)
	_ = last.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var more PicoMessage
	if last.ReadJSON(&more) == nil {
		t.Errorf("a turn that is over is replayed: %+v", more)
	}
}

func TestCanceledStreamIsNotReplayed(t *testing.T) {
	_, ch, dial := startTurnStateChannel(t)
	ch.config.Streaming = config.StreamingConfig{Enabled: true}
	ch.TurnStarted("pico:s1")
	stream, err := ch.BeginStream(context.Background(), "pico:s1")
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.Update(context.Background(), "wrong")
	stream.Cancel(context.Background())
	conn := dial()
	expectTurnState(t, conn, true)
	_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var more PicoMessage
	if conn.ReadJSON(&more) == nil {
		t.Errorf("unexpected message %+v", more)
	}
}
