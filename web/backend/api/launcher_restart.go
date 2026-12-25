package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/audio/tts/local"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/web/backend/relaunch"
)

// LauncherControl is what a restart needs from the launcher's main program.
type LauncherControl struct {
	// Console is true when the launcher shows its log in a console window.
	Console bool
	// Release closes the page and gives up the port.
	Release func()
	// Reopen takes the port again and serves the page as before.
	Reopen func() error
}

type launcherSuccessor interface {
	HandOver() error
}

// launcherRestart is the state of the "Restart launcher" button.
type launcherRestart struct {
	mu      sync.Mutex
	control LauncherControl
	// instance tells the page whether it talks to the old or the new launcher.
	instance string
	running  bool
	failure  string

	// Replaced in tests.
	start      func(port int, console bool) (launcherSuccessor, relaunch.Plan, error)
	exit       func()
	retryDelay time.Duration
}

func newLauncherRestart() *launcherRestart {
	return &launcherRestart{
		instance:   generateSecureToken(),
		start:      startLauncherSuccessor,
		exit:       func() { os.Exit(0) },
		retryDelay: 5 * time.Second,
	}
}

func startLauncherSuccessor(port int, console bool) (launcherSuccessor, relaunch.Plan, error) {
	command, err := relaunch.SameCommand(console)
	if err != nil {
		return nil, relaunch.Plan{}, err
	}
	successor, err := relaunch.Start(context.Background(), command, port)
	if err != nil {
		return nil, relaunch.Plan{}, err
	}
	// The log level is "warn" by default, and this has to be in the log.
	logger.WarnC("web", fmt.Sprintf("Restart: new launcher is ready (PID: %d, started: %s)",
		successor.PID, successor.Method))
	return successor, successor.Plan, nil
}

// SetLauncherControl enables restarting. Without it the restart is refused.
func (h *Handler) SetLauncherControl(control LauncherControl) {
	h.restart.mu.Lock()
	defer h.restart.mu.Unlock()
	h.restart.control = control
}

type launcherRestartStatus struct {
	Instance   string `json:"instance"`
	Restarting bool   `json:"restarting"`
	Error      string `json:"error,omitempty"`
}

type launcherRestartStarted struct {
	Status           string `json:"status"`
	Instance         string `json:"instance"`
	CurrentPort      int    `json:"current_port"`
	Port             int    `json:"port"`
	ThisComputerOnly bool   `json:"this_computer_only"`
}

// handleGetLauncherRestart lets the page find out whether the restart has finished.
//
//	GET /api/system/launcher/restart
func (h *Handler) handleGetLauncherRestart(w http.ResponseWriter, _ *http.Request) {
	h.restart.mu.Lock()
	status := launcherRestartStatus{
		Instance:   h.restart.instance,
		Restarting: h.restart.running,
		Error:      h.restart.failure,
	}
	h.restart.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeBrowserSettingsJSON(w, http.StatusOK, status)
}

// handleRestartLauncher replaces this launcher with a new one that has the same
// options, environment and folder. It answers once the new one has read its settings.
// Until then nothing changes, so an error leaves PicoClaw running as it was. When the
// new launcher fails later, this one opens its page again.
//
//	POST /api/system/launcher/restart
func (h *Handler) handleRestartLauncher(w http.ResponseWriter, _ *http.Request) {
	h.restart.mu.Lock()
	control := h.restart.control
	if h.restart.running || control.Release == nil || control.Reopen == nil {
		running := h.restart.running
		h.restart.mu.Unlock()
		if running {
			writeBrowserSettingsJSON(w, http.StatusConflict,
				map[string]string{"error": "PicoClaw is already restarting."})
			return
		}
		writeBrowserSettingsJSON(w, http.StatusNotImplemented,
			map[string]string{"error": "This launcher cannot restart itself."})
		return
	}
	h.restart.running, h.restart.failure = true, ""
	h.restart.mu.Unlock()

	successor, plan, err := h.restart.start(h.serverPort, control.Console)
	if err != nil {
		h.finishFailedRestart(err)
		writeBrowserSettingsJSON(w, http.StatusInternalServerError,
			map[string]string{"error": "PicoClaw was not restarted and keeps running: " + err.Error()})
		return
	}

	writeBrowserSettingsJSON(w, http.StatusOK, launcherRestartStarted{
		Status:           "restarting",
		Instance:         h.restart.instance,
		CurrentPort:      h.serverPort,
		Port:             plan.Port,
		ThisComputerOnly: plan.ThisComputerOnly,
	})
	go h.handOverTo(successor, control)
}

func (h *Handler) finishFailedRestart(err error) {
	logger.ErrorC("web", fmt.Sprintf("Restart failed, this launcher keeps running: %v", err))
	h.restart.mu.Lock()
	h.restart.running, h.restart.failure = false, err.Error()
	h.restart.mu.Unlock()
}

func (h *Handler) handOverTo(successor launcherSuccessor, control LauncherControl) {
	h.StopGateway()
	control.Release() // waits for the answer to the page
	err := successor.HandOver()
	if err == nil {
		logger.InfoC("web", "Restart: the new launcher serves the page, this one ends")
		stopVoicesBeforeExit()
		h.restart.exit()
		return
	}
	for {
		reopenErr := control.Reopen()
		if reopenErr == nil {
			break
		}
		// Ending now would leave the user without PicoClaw.
		logger.ErrorC("web", fmt.Sprintf("Restart: cannot open the page again, trying again: %v", reopenErr))
		time.Sleep(h.restart.retryDelay)
	}
	h.finishFailedRestart(err)
	h.TryAutoStartGateway()
}

// stopVoicesBeforeExit must not keep the old launcher alive. Voices that it does not
// stop in time end with this process on Windows.
func stopVoicesBeforeExit() {
	done := make(chan struct{})
	go func() {
		local.StopAll()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}
