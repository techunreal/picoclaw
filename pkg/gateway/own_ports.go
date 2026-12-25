package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

	"github.com/sipeed/picoclaw/pkg/config"
)

// defaultLauncherPort is where the launcher listens without any settings.
const defaultLauncherPort = 18800

// picoclawPorts returns the ports that belong to PicoClaw itself. The launcher tells
// its port when it starts the gateway. A gateway that was started in another way
// finds it in the launcher's settings, which can change while it runs.
func picoclawPorts(gatewayPort int, configPath string) func() []int {
	started, _ := strconv.Atoi(os.Getenv(config.EnvLauncherPort))
	return func() []int {
		ports := []int{gatewayPort}
		if started > 0 {
			ports = append(ports, started)
		}
		saved := struct {
			Port int `json:"port"`
		}{Port: defaultLauncherPort}
		if data, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "launcher-config.json")); err == nil {
			_ = json.Unmarshal(data, &saved)
		}
		return append(ports, saved.Port)
	}
}
