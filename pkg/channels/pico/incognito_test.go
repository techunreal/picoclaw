package pico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

// The ID says that a chat is incognito, also when the page or the message does not.
func TestIncognitoIDMarksTheMessage(t *testing.T) {
	msgBus, _, dial := startChannel(t)
	logFile := filepath.Join(t.TempDir(), "gateway.log")
	level := logger.GetLevel()
	logger.SetLevel(logger.DEBUG)
	if err := logger.EnableFileLogging(logFile); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logger.DisableFileLogging(); logger.SetLevel(level) })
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
			Type: TypeMessageSend, ID: "m", SessionID: test.session, Payload: map[string]any{"content": "TEXTOFTHECHAT"},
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
		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		if logged := strings.Contains(string(data), "TEXTOFTHECHAT"); logged && test.incognito != "" {
			t.Errorf("%+v: the text is in the log", test)
		}
	}
}
