package api

import (
	"encoding/json"
	"net/http"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// addFileChanges puts what the answers of a chat changed at the messages that they answer.
// They are found by time, because the changes are stored apart from the chat. Those of
// answers that the chat does not show any more are left out.
func addFileChanges(messages []sessionChatMessage, path string) {
	changes, err := agentfiles.ReadChanges(path)
	if err != nil {
		logger.WarnCF("sessions", "Could not read the changes of a chat", map[string]any{"error": err.Error()})
		return
	}
	for _, change := range changes {
		ended := change.Answer.EndedAt
		if ended.IsZero() { // still running, or PicoClaw was closed
			ended = change.At
		}
		at := -1
		for i, msg := range messages {
			if msg.CreatedAt != nil && !msg.CreatedAt.After(ended) && (msg.Role == "user" || at < 0) {
				at = i
			}
		}
		if at >= 0 {
			messages[at].FileChanges = append(messages[at].FileChanges, change.View())
		}
	}
}

// handleUndoChange takes back what an answer did to a file. The gateway does it, because it
// also has the changes of incognito chats and tells the other open pages.
//
//	POST /api/sessions/{id}/changes/{change}/undo
func (h *Handler) handleUndoChange(w http.ResponseWriter, r *http.Request) {
	stored, _, err := h.storedChat(r.PathValue("id"))
	if err != nil {
		writeBrowserSettingsError(w, http.StatusInternalServerError, "undo_failed", err.Error())
		return
	}
	body, err := json.Marshal(map[string]any{
		"chat_id": r.PathValue("id"), "keys": chatSessionKeys(stored), "change_id": r.PathValue("change"),
	})
	if err != nil {
		writeBrowserSettingsError(w, http.StatusInternalServerError, "undo_failed", err.Error())
		return
	}
	answer, status, err := h.callGateway(http.MethodPost, "/sessions/undo-change", body)
	writePermissionAnswer(w, answer, status, err)
}
