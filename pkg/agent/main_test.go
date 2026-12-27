package agent

import (
	"fmt"
	"os"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

// testHomeEnv is set for the tests and the programs that they start. Some tests start this
// program again as a helper, which ends without coming back to TestMain.
const testHomeEnv = "PICOCLAW_AGENT_TEST_HOME"

// TestMain keeps every test out of the folder of the installed PicoClaw: the file tools
// store earlier versions there.
func TestMain(m *testing.M) {
	if os.Getenv(testHomeEnv) != "" {
		os.Exit(m.Run())
	}
	home, err := os.MkdirTemp("", "picoclaw-agent-test-*")
	if err == nil {
		err = os.Setenv(config.EnvHome, home)
	}
	if err == nil {
		err = os.Setenv(testHomeEnv, home)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
