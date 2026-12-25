package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/audio/tts/local"
)

func TestShutdownEndsTheLocalVoices(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PICOCLAW_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "tts"), 0o755); err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(home, "tts", "registry.json")
	if err := os.WriteFile(registry, []byte(`{"voice":{"recipe_id":"voice"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	manager := local.Default()

	NewHandler(filepath.Join(home, "config.json")).Shutdown()

	if _, err := manager.Acquire(t.Context(), "voice"); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Errorf("Acquire after Shutdown: %v; want an error about the shutdown", err)
	}
}
