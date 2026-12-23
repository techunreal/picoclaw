package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// missingWorkspaces returns the agent folders outside the managed location that cannot
// be found, for example on a drive that is not connected. Their chats would look
// deleted.
func missingWorkspaces(cfg *config.Config) []string {
	folders := []string{expandHomePath(cfg.Agents.Defaults.Workspace)}
	for i := range cfg.Agents.List {
		if workspace, source := effectiveAgentWorkspace(cfg, cfg.Agents.List[i]); source == "config" {
			folders = append(folders, workspace)
		}
	}
	var missing []string
	for _, folder := range folders {
		if _, err := os.Stat(folder); err != nil {
			missing = append(missing, folder)
		}
	}
	return missing
}

// handleChatDatabase shows what "Clean up chat database" would delete.
//
//	GET /api/backup/chat-database
func (h *Handler) handleChatDatabase(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeBackupError(w, http.StatusInternalServerError, "config_load_failed", err.Error())
		return
	}
	found, err := sessionpurge.FindOrphans(r.Context(), allSessionDirs(cfg))
	if err != nil {
		writeBackupError(w, http.StatusInternalServerError, "chat_database_unreadable",
			"Could not read the chat database: "+err.Error())
		return
	}
	found.Problems = append(found.Problems, missingWorkspaces(cfg)...)
	writeBackupJSON(w, http.StatusOK, found)
}

// handleCleanChatDatabase deletes the records without a chat. The request names the
// number of chats that the user agreed to.
//
//	POST /api/backup/chat-database/clean
func (h *Handler) handleCleanChatDatabase(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Chats *int `json:"chats"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&request); err != nil || request.Chats == nil {
		writeBackupError(w, http.StatusBadRequest, "not_confirmed", "The number of chats to delete is required.")
		return
	}
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeBackupError(w, http.StatusInternalServerError, "config_load_failed", err.Error())
		return
	}
	if missing := missingWorkspaces(cfg); len(missing) > 0 {
		writeBackupError(w, http.StatusConflict, "uncertain",
			"Nothing was deleted, because an agent folder cannot be found: "+missing[0])
		return
	}
	dirs := allSessionDirs(cfg)
	result, err := sessionpurge.DeleteOrphans(r.Context(), dirs, *request.Chats)
	switch {
	case errors.Is(err, sessionpurge.ErrUncertain):
		writeBackupError(w, http.StatusConflict, "uncertain", "Nothing was deleted, because "+err.Error())
		return
	case errors.Is(err, sessionpurge.ErrChanged):
		writeBackupError(w, http.StatusConflict, "changed",
			"The number of chats has changed. Nothing was deleted. Check the new number and confirm again.")
		return
	case err != nil:
		logger.ErrorCF("sessions", "Could not clean up the chat database", map[string]any{"error": err.Error()})
		writeBackupError(w, http.StatusInternalServerError, "clean_failed",
			"The cleanup did not finish. Try again: "+err.Error())
		return
	}
	after, err := sessionpurge.FindOrphans(r.Context(), dirs)
	if err != nil {
		writeBackupError(w, http.StatusInternalServerError, "chat_database_unreadable", err.Error())
		return
	}
	writeBackupJSON(w, http.StatusOK, map[string]any{
		"chats": result.Chats, "messages": result.Messages, "bytes": after.Bytes,
	})
}
