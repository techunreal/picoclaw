package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	ppid "github.com/sipeed/picoclaw/pkg/pid"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// storedChat returns everything that is stored for a chat of the Web UI, and the
// sessions folders of all agents. One chat can have several sessions: one for each
// agent that answered in it, and files of older versions.
func (h *Handler) storedChat(chatID string) ([]sessionpurge.Session, []string, error) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		return nil, nil, err
	}
	dirs := allSessionDirs(cfg)
	var chat []sessionpurge.Session
	for _, stored := range sessionpurge.List(dirs).Sessions {
		if ref, ok := storedSessionRef(stored); ok && ref.ID == chatID {
			chat = append(chat, stored)
		}
	}
	return chat, dirs, nil
}

func storedSessionRef(stored sessionpurge.Session) (picoJSONLSessionRef, bool) {
	if stored.Meta.Key != "" {
		return sessionRefFromMeta(stored.Meta)
	}
	return jsonlSessionRefFromFilename(stored.Base + ".jsonl")
}

func chatSessionKeys(chat []sessionpurge.Session) []string {
	keys := make([]string, 0, len(chat))
	for _, stored := range chat {
		if ref, ok := storedSessionRef(stored); ok {
			keys = append(keys, ref.Key)
		}
	}
	return keys
}

// allSessionDirs returns the sessions folder of every agent, including agent folders
// that are on disk without being in the config.
func allSessionDirs(cfg *config.Config) []string {
	dirs := []string{resolveSessionsDir(cfg.Agents.Defaults.Workspace)}
	for i := range cfg.Agents.List {
		workspace, _ := effectiveAgentWorkspace(cfg, cfg.Agents.List[i])
		dirs = append(dirs, resolveSessionsDir(workspace))
	}
	agentsRoot := filepath.Dir(derivedAgentWorkspace(cfg, "probe"))
	entries, _ := os.ReadDir(agentsRoot)
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(agentsRoot, entry.Name(), "sessions"))
		}
	}
	seen := make(map[string]bool, len(dirs))
	unique := dirs[:0]
	for _, dir := range dirs {
		if dir = filepath.Clean(dir); !seen[dir] {
			seen[dir] = true
			unique = append(unique, dir)
		}
	}
	return unique
}

// deletionError is a refusal that the user can read.
type deletionError struct {
	status  int
	code    string
	message string
}

func (e *deletionError) Error() string { return e.message }

// forgetInGateway asks a running gateway to stop working on something and to stop
// storing it. Without a gateway there is nothing to do and asked is false. An error means that the
// gateway could store it again, so nothing may be deleted.
func (h *Handler) forgetInGateway(ctx context.Context, path string, request, response any) (asked bool, err error) {
	if !h.gatewayAvailableForProxy() {
		// The process can be there before it answers.
		if ppid.ReadPidFileWithCheck(globalConfigDir()) != nil {
			return false, &deletionError{
				http.StatusServiceUnavailable, "gateway_starting",
				"The gateway is starting or not responding. Nothing was deleted. Try again in a moment.",
			}
		}
		return false, nil
	}
	pidData := ppid.ReadPidFileWithCheck(globalConfigDir())
	if pidData == nil || strings.TrimSpace(pidData.Token) == "" {
		return false, &deletionError{
			http.StatusServiceUnavailable, "gateway_token_unavailable",
			"The gateway session token is unavailable. Nothing was deleted. Restart the gateway and try again.",
		}
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return false, err
	}
	target := h.gatewayProxyURL()
	target.Path = path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(pidData.Token))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return true, &deletionError{
			http.StatusBadGateway, "gateway_error", "The gateway did not answer. Nothing was deleted.",
		}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var problem struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &problem) != nil || problem.Error == "" {
			problem.Code, problem.Error = "gateway_error", "The gateway could not handle the request. Nothing was deleted."
		}
		return true, &deletionError{resp.StatusCode, problem.Code, problem.Error}
	}
	if response == nil {
		return true, nil
	}
	return true, json.Unmarshal(body, response)
}

func writeDeletionError(w http.ResponseWriter, err error) {
	var refusal *deletionError
	if !errors.As(err, &refusal) {
		refusal = &deletionError{
			http.StatusInternalServerError, "delete_failed",
			"Not everything could be deleted. Try again: " + err.Error(),
		}
	}
	writeJSON(w, refusal.status, map[string]any{"code": refusal.code, "error": refusal.message})
}
