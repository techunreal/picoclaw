package local

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestSidecarHelperProcess is not a test: the tests below run it as a separate
// process that stands in for a sidecar or for an unrelated program.
func TestSidecarHelperProcess(t *testing.T) {
	if os.Getenv("PICOCLAW_TTS_TEST_HELPER") != "1" {
		t.Skip("helper process")
	}
	time.Sleep(time.Minute)
}

func startHelper(t *testing.T, args ...string) (pid int, exited <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestSidecarHelperProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "PICOCLAW_TTS_TEST_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	return cmd.Process.Pid, done
}

func TestRecordedPIDIsKilledOnlyWhenItIsOurSidecar(t *testing.T) {
	actions := map[string]func(*Manager){
		"stop": func(m *Manager) { m.Stop("voice") },
		// The restart itself fails because no Python is installed here; only the
		// cleanup of the old process matters.
		"restart": func(m *Manager) { _, _ = m.Acquire(context.Background(), "voice") },
	}
	for actionName, action := range actions {
		for _, tc := range []struct {
			name     string
			args     func(m *Manager, installed Installed) []string
			wantDead bool
		}{
			{"unrelated program", func(*Manager, Installed) []string { return nil }, false},
			{"sidecar of another model", func(m *Manager, _ Installed) []string {
				return []string{m.serverPath(), "--model-dir", m.modelDir("other"), "--token", "other-token"}
			}, false},
			{"our sidecar", func(m *Manager, installed Installed) []string {
				return []string{m.serverPath(), "--model-dir", installed.Dir, "--token", installed.Token}
			}, true},
		} {
			t.Run(actionName+"/"+tc.name, func(t *testing.T) {
				m := NewManager(filepath.Join(t.TempDir(), "with space"))
				m.silentAfter = 0
				installed := Installed{RecipeID: "voice", Dir: m.modelDir("voice"), Token: "voice-token"}
				pid, exited := startHelper(t, tc.args(m, installed)...)
				installed.PID = pid
				if err := os.MkdirAll(installed.Dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := m.saveRegistry(installed); err != nil {
					t.Fatal(err)
				}

				action(m)

				wait := 500 * time.Millisecond
				if tc.wantDead {
					wait = 10 * time.Second
				}
				dead := false
				select {
				case <-exited:
					dead = true
				case <-time.After(wait):
				}
				if dead != tc.wantDead {
					t.Errorf("process dead = %v, want %v", dead, tc.wantDead)
				}
				if got := m.loadRegistry()["voice"].PID; got != 0 {
					t.Errorf("recorded PID = %d, want 0", got)
				}
			})
		}
	}
}
