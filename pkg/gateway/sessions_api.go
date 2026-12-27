package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/cron"
)

const sessionsAPIBasePath = "/sessions/"

// sessionForgetter is the part of agent.AgentLoop the sessions API needs.
type sessionForgetter interface {
	ForgetSessions(ctx context.Context, sessionKeys []string) error
	ForgetAgent(ctx context.Context, agentID string) error
	CloseIncognitoChat(ctx context.Context, channel, chatID string, stopWork bool) (bool, error)
	UndoFileChange(ctx context.Context, chatID string, sessionKeys []string, id string) (agentfiles.View, error)
}

type sessionsAPIHandler struct {
	loop  sessionForgetter
	cron  *cron.CronService
	token string
}

// registerSessionsAPI mounts the internal API that the launcher calls before it deletes
// a chat or an agent, so that the running gateway does not store it again, when the user
// leaves an incognito chat, and to undo what an answer changed.
func registerSessionsAPI(manager *channels.Manager, loop sessionForgetter, cronService *cron.CronService, token string) {
	if manager == nil || loop == nil {
		return
	}
	manager.Mount(sessionsAPIBasePath, &sessionsAPIHandler{loop: loop, cron: cronService, token: token})
}

func (h *sessionsAPIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !bearerTokenMatches(r, h.token) {
		writeSubagentsAPIError(w, http.StatusUnauthorized, "unauthorized", "Invalid or missing gateway token.")
		return
	}
	action := strings.Trim(strings.TrimPrefix(r.URL.Path, "/sessions"), "/")
	if action != "forget" && action != "forget-agent" && action != "close-incognito" && action != "undo-change" {
		writeSubagentsAPIError(w, http.StatusNotFound, "not_found", "Endpoint not found.")
		return
	}
	if r.Method != http.MethodPost {
		writeSubagentsAPIMethodNotAllowed(w)
		return
	}
	var request struct {
		Keys    []string `json:"keys"`
		AgentID string   `json:"agent_id"`
		// For close-incognito and undo-change: the ID that the Web UI gave the chat.
		ChatID   string `json:"chat_id"`
		StopWork bool   `json:"stop_work"`
		ChangeID string `json:"change_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
		writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON request body.")
		return
	}
	if action == "forget-agent" {
		h.forgetAgent(w, r, request.AgentID)
		return
	}
	if action == "close-incognito" {
		h.closeIncognito(w, r, request.ChatID, request.StopWork)
		return
	}
	if action == "undo-change" {
		h.undoChange(w, r, request.ChatID, request.Keys, request.ChangeID)
		return
	}
	if err := h.loop.ForgetSessions(r.Context(), request.Keys); err != nil {
		writeForgetError(w, err)
		return
	}
	writeSubagentsJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *sessionsAPIHandler) closeIncognito(w http.ResponseWriter, r *http.Request, chatID string, stopWork bool) {
	if strings.TrimSpace(chatID) == "" {
		writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_chat", "Chat id is required.")
		return
	}
	closed, err := h.loop.CloseIncognitoChat(r.Context(), "pico", "pico:"+chatID, stopWork)
	if err != nil {
		writeForgetError(w, err)
		return
	}
	writeSubagentsJSON(w, http.StatusOK, map[string]bool{"closed": closed})
}

func (h *sessionsAPIHandler) undoChange(
	w http.ResponseWriter, r *http.Request, chatID string, keys []string, changeID string,
) {
	change, err := h.loop.UndoFileChange(r.Context(), "pico:"+chatID, keys, changeID)
	for _, known := range []struct {
		err    error
		status int
		code   string
	}{
		{agentfiles.ErrNoChange, http.StatusNotFound, "not_found"},
		{agentfiles.ErrChangedSince, http.StatusConflict, "changed_since"},
		{agentfiles.ErrNotKept, http.StatusConflict, "not_kept"},
		{agentfiles.ErrNoVersion, http.StatusGone, "version_gone"},
		{agentfiles.ErrBusy, http.StatusConflict, "busy"},
	} {
		if errors.Is(err, known.err) {
			writeSubagentsAPIError(w, known.status, known.code, err.Error())
			return
		}
	}
	if err != nil {
		writeSubagentsAPIError(w, http.StatusInternalServerError, "undo_failed", err.Error())
		return
	}
	writeSubagentsJSON(w, http.StatusOK, change)
}

// forgetAgent also removes the tasks of the agent, because the running service would
// write them back to the file.
func (h *sessionsAPIHandler) forgetAgent(w http.ResponseWriter, r *http.Request, agentID string) {
	if strings.TrimSpace(agentID) == "" {
		writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_agent", "Agent id is required.")
		return
	}
	if err := h.loop.ForgetAgent(r.Context(), agentID); err != nil {
		writeForgetError(w, err)
		return
	}
	var jobIDs []string
	if h.cron != nil {
		var err error
		if jobIDs, err = h.cron.RemoveJobsOfAgent(agentID); err != nil {
			writeForgetError(w, err)
			return
		}
	}
	writeSubagentsJSON(w, http.StatusOK, map[string]any{"job_ids": jobIDs})
}

func writeForgetError(w http.ResponseWriter, err error) {
	if errors.Is(err, agent.ErrSessionBusy) {
		writeSubagentsAPIError(w, http.StatusConflict, "still_running",
			"A task is still running and did not stop. Nothing was deleted. Try again in a moment.")
		return
	}
	writeSubagentsAPIError(w, http.StatusInternalServerError, "forget_failed", err.Error())
}
