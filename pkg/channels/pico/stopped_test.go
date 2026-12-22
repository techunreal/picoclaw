package pico

import (
	"context"
	"testing"
	"time"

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

// A page reload closes the only connection for a moment. The turn must go on, and
// the reloaded page must get the answer.
func TestStream_SurvivesReload(t *testing.T) {
	_, ch, dial := startTurnStateChannel(t)
	ch.config.Streaming = config.StreamingConfig{Enabled: true, ThrottleSeconds: 1, MinGrowthChars: 1}
	streamer, err := ch.BeginStream(context.Background(), "pico:s1")
	if err != nil {
		t.Fatal(err)
	}
	reasoning := streamer.(bus.ReasoningStreamer)
	send := func(text string) {
		t.Helper()
		s := streamer.(*picoStreamer)
		s.lastAt, s.reasoningLastAt = time.Time{}, time.Time{}
		if err := reasoning.UpdateReasoning(context.Background(), "think "+text); err != nil {
			t.Fatalf("UpdateReasoning(%q): %v", text, err)
		}
		if err := streamer.Update(context.Background(), text); err != nil {
			t.Fatalf("Update(%q): %v", text, err)
		}
	}
	send("one")

	page := dial()
	expectTurnState(t, page, false)
	send("one two")
	if msg := readPico(t, page); msg.Payload[PayloadKeyContent] != "think one two" {
		t.Fatalf("reasoning after reload = %+v", msg)
	}
	msg := readPico(t, page)
	if msg.Payload[PayloadKeyContent] != "one two" || msg.Payload["message_id"] == "" {
		t.Fatalf("answer after reload = %+v", msg)
	}

	page.Close()
	for deadline := time.Now().Add(5 * time.Second); ch.currentConnCount() > 0; {
		if time.Now().After(deadline) {
			t.Fatal("the connection is still open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := streamer.Finalize(context.Background(), "one two three"); err != nil {
		t.Fatalf("Finalize without a page: %v", err)
	}
}
