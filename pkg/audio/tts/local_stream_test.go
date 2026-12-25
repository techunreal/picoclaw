package tts

import (
	"io"
	"strings"
	"testing"
)

type wavStream struct{ io.Reader }

func (wavStream) AudioFileMeta() (string, string) { return ".wav", "audio/wav" }
func (wavStream) Close() error                    { return nil }

func TestLocalStreamIsInUseUntilItIsClosed(t *testing.T) {
	released := false
	stream := &localTTSStream{
		ReadCloser: wavStream{strings.NewReader("RIFF")},
		release:    func() { released = true },
	}
	if ext, contentType := stream.AudioFileMeta(); ext != ".wav" || contentType != "audio/wav" {
		t.Errorf("AudioFileMeta() = %q, %q", ext, contentType)
	}
	if data, err := io.ReadAll(stream); err != nil || string(data) != "RIFF" || released {
		t.Fatalf("read %q, %v, released %v", data, err, released)
	}
	if err := stream.Close(); err != nil || !released {
		t.Errorf("Close() = %v, released %v", err, released)
	}
}
