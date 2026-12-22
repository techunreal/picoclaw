package pico

import (
	"context"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
)

func TestFinalizeStopped_SendsHeldBackTextAndMark(t *testing.T) {
	ch := newTestPicoChannel(t)
	ch.config.Streaming = config.StreamingConfig{Enabled: true, ThrottleSeconds: 60, MinGrowthChars: 1}
	if err := ch.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer ch.Stop(context.Background())
	conn, received, cleanup := newTestPicoWebSocket(t)
	defer cleanup()
	ch.addConnForTest(&picoConn{id: "conn-1", conn: conn, sessionID: "sess-1"})

	streamer, err := ch.BeginStream(context.Background(), "pico:sess-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Half", "Half an answer"} {
		if err := streamer.Update(context.Background(), text); err != nil {
			t.Fatal(err)
		}
	}
	first := mustReceivePicoMessage(t, received)
	if _, ok := first.Payload[PayloadKeyStopped]; ok || first.Payload[PayloadKeyContent] != "Half" {
		t.Fatalf("first = %+v", first)
	}
	if err := streamer.(bus.StoppableStreamer).FinalizeStopped(context.Background(), "Half an answer"); err != nil {
		t.Fatal(err)
	}
	last := mustReceivePicoMessage(t, received)
	if last.Type != TypeMessageUpdate || last.Payload["message_id"] != first.Payload["message_id"] ||
		last.Payload[PayloadKeyContent] != "Half an answer" || last.Payload[PayloadKeyStopped] != true {
		t.Fatalf("last = %+v", last)
	}
}

func TestSend_StoppedNoteWithoutText(t *testing.T) {
	ch := newTestPicoChannel(t)
	if err := ch.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer ch.Stop(context.Background())
	conn, received, cleanup := newTestPicoWebSocket(t)
	defer cleanup()
	ch.addConnForTest(&picoConn{id: "conn-1", conn: conn, sessionID: "sess-1"})

	if _, err := ch.Send(context.Background(), bus.OutboundMessage{
		ChatID:  "pico:sess-1",
		Context: bus.InboundContext{Raw: map[string]string{"stopped": "true"}},
	}); err != nil {
		t.Fatal(err)
	}
	msg := mustReceivePicoMessage(t, received)
	if msg.Type != TypeMessageCreate || msg.Payload[PayloadKeyContent] != "" || msg.Payload[PayloadKeyStopped] != true {
		t.Fatalf("message = %+v", msg)
	}
}
