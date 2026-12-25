package gateway

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestPicoclawPorts(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv(config.EnvLauncherPort, "18801")
	ports := picoclawPorts(18811, configPath)
	if got := ports(); !slices.Equal(got, []int{18811, 18801, 18800}) {
		t.Errorf("without launcher settings: %v", got)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(configPath), "launcher-config.json"), []byte(`{"port": 19000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ports(); !slices.Equal(got, []int{18811, 18801, 19000}) {
		t.Errorf("with a saved port: %v", got)
	}
	t.Setenv(config.EnvLauncherPort, "")
	if got := picoclawPorts(18811, configPath)(); !slices.Equal(got, []int{18811, 19000}) {
		t.Errorf("started without the launcher: %v", got)
	}
}
