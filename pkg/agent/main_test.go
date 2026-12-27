package agent

import (
	"fmt"
	"os"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

// TestMain keeps every test out of the folder of the installed PicoClaw: the file tools
// store earlier versions there.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "picoclaw-agent-test-*")
	if err == nil {
		err = os.Setenv(config.EnvHome, home)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
