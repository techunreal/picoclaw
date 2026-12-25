package pico

import (
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The page sends a ping right after every message. The answer tells it that the message
// was taken over, so it must not come earlier.
func TestPingIsAnsweredAfterTheMessageBeforeIt(t *testing.T) {
	msgBus, _, dial := startTurnStateChannel(t)
	conn := dial()
	defer conn.Close()
	for range 20 {
		for _, msg := range []PicoMessage{
			{Type: TypeMessageSend, ID: "m", Payload: map[string]any{"content": "hello"}},
			{Type: TypePing, ID: "p"},
		} {
			if err := conn.WriteJSON(msg); err != nil {
				t.Fatal(err)
			}
		}
		waitForPong(t, conn)
		select {
		case got := <-msgBus.InboundChan():
			if got.Content != "hello" {
				t.Fatalf("content = %q", got.Content)
			}
		default:
			t.Fatal("the ping was answered before the message was taken over")
		}
	}
}

func waitForPong(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	for {
		var msg PicoMessage
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == TypePong && msg.ID == "p" {
			return
		}
	}
}
