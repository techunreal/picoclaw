package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/permission"
)

const permissionsAPIBasePath = "/permissions/"

// permissionController is the part of agent.AgentLoop the permissions API needs.
type permissionController interface {
	PermissionState(channel, chatID string) agent.PermissionState
	AnswerQuestion(id string, answer permission.Answer) (
		question permission.Question, decision permission.Decision, first, known bool)
	SetPermissionMode(mode permission.Mode) error
	RemoveAllowedCommand(id string) error
	RevokeChatCommands(channel, chatID string)
	SetNextAnswerAllowed(channel, chatID string, on bool)
}

type permissionsAPIHandler struct {
	loop  permissionController
	token string
}

// registerPermissionsAPI mounts the internal API with which the launcher passes on what the
// signed-in user answers and sets.
func registerPermissionsAPI(manager *channels.Manager, loop permissionController, token string) {
	if manager == nil || loop == nil {
		return
	}
	manager.Mount(permissionsAPIBasePath, &permissionsAPIHandler{loop: loop, token: token})
}

// webChat returns the address of a chat of the Web UI, or "".
func webChat(id string) string {
	if id = strings.TrimSpace(id); id == "" {
		return ""
	}
	return "pico:" + id
}

// ServeHTTP answers:
//
//	GET    /permissions/state?chat_id=...
//	PUT    /permissions/mode             {"mode": "normal"}
//	PUT    /permissions/chat             {"chat_id": "...", "commands": false, "next_answer": true}
//	POST   /permissions/questions/{id}   {"decision": "once", "kinds": ["commands"]}
//	DELETE /permissions/commands/{id}
func (h *permissionsAPIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !bearerTokenMatches(r, h.token) {
		writeSubagentsAPIError(w, http.StatusUnauthorized, "unauthorized", "Invalid or missing gateway token.")
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, permissionsAPIBasePath), "/")
	name, id, _ := strings.Cut(path, "/")
	var request struct {
		Mode       string              `json:"mode"`
		ChatID     string              `json:"chat_id"`
		Commands   *bool               `json:"commands"`
		NextAnswer *bool               `json:"next_answer"`
		Decision   permission.Decision `json:"decision"`
		Kinds      []permission.Kind   `json:"kinds"`
	}
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&request); err != nil {
			writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_json", "Invalid JSON request body.")
			return
		}
	}

	switch r.Method + " " + name {
	case "GET state":
		chat := webChat(r.URL.Query().Get("chat_id"))
		writeSubagentsJSON(w, http.StatusOK, h.loop.PermissionState("pico", chat))
		return
	case "PUT mode":
		mode, ok := permission.ParseMode(request.Mode)
		if !ok {
			writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_mode", "Unknown permission mode.")
			return
		}
		if err := h.loop.SetPermissionMode(mode); err != nil {
			writeSubagentsAPIError(w, http.StatusInternalServerError, "save_failed", err.Error())
			return
		}
	case "PUT chat":
		chat := webChat(request.ChatID)
		if chat == "" {
			writeSubagentsAPIError(w, http.StatusBadRequest, "invalid_chat", "Chat id is required.")
			return
		}
		// Commands are only allowed in a question, where the user sees one.
		if request.Commands != nil && !*request.Commands {
			h.loop.RevokeChatCommands("pico", chat)
		}
		if request.NextAnswer != nil {
			h.loop.SetNextAnswerAllowed("pico", chat, *request.NextAnswer)
		}
	case "DELETE commands":
		if err := h.loop.RemoveAllowedCommand(id); err != nil {
			writeSubagentsAPIError(w, http.StatusInternalServerError, "save_failed", err.Error())
			return
		}
	case "POST questions":
		question, decision, first, known := h.loop.AnswerQuestion(id,
			permission.Answer{Decision: request.Decision, Kinds: request.Kinds})
		if !known {
			writeSubagentsAPIError(w, http.StatusNotFound, "not_found", "This question is no longer open.")
			return
		}
		// A later answer from another device is told what counts.
		writeSubagentsJSON(w, http.StatusOK, map[string]any{
			"decision": decision, "first": first, "question": question,
		})
		return
	default:
		writeSubagentsAPIError(w, http.StatusNotFound, "not_found", "Endpoint not found.")
		return
	}
	writeSubagentsJSON(w, http.StatusOK, map[string]any{"ok": true})
}
