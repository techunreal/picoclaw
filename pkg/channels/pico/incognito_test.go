package pico

import (
	"testing"
	"time"
)

// The ID says that a chat is incognito, also when the page or the message does not.
func TestIncognitoIDMarksTheMessage(t *testing.T) {
	msgBus, _, dial := startChannel(t)
	for _, test := range []struct {
		query, session    string
		incognito, memory string
	}{
		{"session_id=incognito-1&memory=on", "", "true", "false"},
		{"session_id=incognito-1", "", "true", "false"},
		{"session_id=normal&memory=on", "incognito-1", "true", "false"},
		{"session_id=old&incognito=1&memory=on", "", "true", "false"},
		{"session_id=normal&memory=on", "", "", "true"},
		{"session_id=normal", "", "", ""},
	} {
		conn := dial(test.query)
		if err := conn.WriteJSON(PicoMessage{
			Type: TypeMessageSend, ID: "m", SessionID: test.session, Payload: map[string]any{"content": "hello"},
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case msg := <-msgBus.InboundChan():
			if raw := msg.Context.Raw; raw["incognito"] != test.incognito || raw["memory_enabled"] != test.memory {
				t.Errorf("%+v: raw = %v", test, raw)
			}
		case <-time.After(time.Minute):
			t.Fatal("no message")
		}
		conn.Close()
	}
}
