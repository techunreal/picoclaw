package api

import (
	"encoding/json"
	"io"
	"net/http"
)

// handleCloseIncognito ends an incognito chat that the user leaves. The answer has
// "closed": false when a turn or a sub-agent is still working and stop_work was not set.
//
//	POST /api/incognito/{id}/close
func (h *Handler) handleCloseIncognito(w http.ResponseWriter, r *http.Request) {
	var request struct {
		StopWork bool `json:"stop_work"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&request); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	// Without a gateway nothing works and nothing is in memory.
	answer := struct {
		Closed bool `json:"closed"`
	}{Closed: true}
	if _, err := h.forgetInGateway(r.Context(), "/sessions/close-incognito", map[string]any{
		"chat_id": r.PathValue("id"), "stop_work": request.StopWork,
	}, &answer); err != nil {
		writeDeletionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}
