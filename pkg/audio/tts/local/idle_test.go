package local

import (
	"testing"
	"time"
)

func TestDefaultIdleTimeout(t *testing.T) {
	manager := NewManager(t.TempDir())
	if manager.IdleTimeout() != 10*time.Minute {
		t.Fatalf("idle timeout = %v, want 10m", manager.IdleTimeout())
	}
}
