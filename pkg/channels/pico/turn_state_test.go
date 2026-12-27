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
	msgBus, ch, dialWith := startChannel(t)
	return msgBus, ch, func() *websocket.Conn { return dialWith("session_id=s1") }
}

// startChannel returns a function that connects with the given query.
func startChannel(t *testing.T) (*bus.MessageBus, *PicoChannel, func(query string) *websocket.Conn) {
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
	dial := func(query string) *websocket.Conn {
		t.Helper()
		url := "ws" + strings.TrimPrefix(server.URL, "http") + "/pico/ws?" + query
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
	_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
	var msg PicoMessage
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	return msg
}

// expectNothingMore checks that no message is on its way: the answer to a ping comes first.
func expectNothingMore(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	if err := conn.WriteJSON(PicoMessage{Type: TypePing, ID: "last"}); err != nil {
		t.Fatal(err)
	}
	if msg := readPico(t, conn); msg.Type != TypePong || msg.ID != "last" {
		t.Errorf("unexpected message %+v", msg)
	}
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
			case <-time.After(time.Minute):
				t.Fatal("normal message was not forwarded")
			}

			ch.TurnEnded("pico:s1")
			send("rewind-2", map[string]any{"content": "again", flag: true})
			select {
			case inbound := <-msgBus.InboundChan():
				if inbound.Context.Raw[flag] != "true" {
					t.Fatalf("inbound = %+v", inbound)
				}
			case <-time.After(time.Minute):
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
		expectNothingMore(t, conn)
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
	expectNothingMore(t, last) // a turn that is over is not replayed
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
	expectNothingMore(t, conn)
}
