package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/channels"
)

const sessionsAPIBasePath = "/sessions/"

// sessionForgetter is the part of agent.AgentLoop the sessions API needs.
type sessionForgetter interface {
	ForgetSessions(ctx context.Context, sessionKeys []string) error
}

type sessionsAPIHandler struct {
	loop  sessionForgetter
	token string
}

// registerSessionsAPI mounts the internal API that the launcher calls before it deletes
// a chat, so that the running gateway does not store the chat again.
func registerSessionsAPI(manager *channels.Manager, loop sessionForgetter, token string) {
	if manager == nil || loop == nil {
		return
	}
	manager.Mount(sessionsAPIBasePath, &sessionsAPIHandler{loop: loop, token: token})
}

func (h *sessionsAPIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !bearerTokenMatches(r, h.token) {
		writeSubagentsAPIError(w, http.StatusUnauthorized, "unauthorized", "Invalid or missing gateway token.")
		return
	}
	if strings.Trim(strings.TrimPrefix(r.URL.Path, "/sessions"), "/") != "forget" {
		writeSubagentsAPIError(w, http.StatusNotFound, "not_found", "Endpoint not found.")
		return
	}
	if r.Method != http.MethodPost {
		writeSubagentsAPIMethodNotAllowed(w)
		return
	}
	var request struct {
		Keys []string `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
		writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON request body.")
		return
	}
	if err := h.loop.ForgetSessions(r.Context(), request.Keys); err != nil {
		writeForgetError(w, err)
		return
	}
	writeSubagentsJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeForgetError(w http.ResponseWriter, err error) {
	if errors.Is(err, agent.ErrSessionBusy) {
		writeSubagentsAPIError(w, http.StatusConflict, "still_running",
			"A task is still running and did not stop. Nothing was deleted. Try again in a moment.")
		return
	}
	writeSubagentsAPIError(w, http.StatusInternalServerError, "forget_failed", err.Error())
}
