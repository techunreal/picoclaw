package api

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

// The gateway reads the setting when it starts, so the page has to ask for a restart.
func TestMarkOutsideContentNeedsARestart(t *testing.T) {
	cfg := config.DefaultConfig()
	missing := computeConfigSignature(cfg)
	on, off := true, false
	cfg.Tools.MarkOutsideContent = &on
	if computeConfigSignature(cfg) != missing {
		t.Error("saving the default asks for a restart")
	}
	cfg.Tools.MarkOutsideContent = &off
	if computeConfigSignature(cfg) == missing {
		t.Error("switching it off does not ask for a restart")
	}
}
