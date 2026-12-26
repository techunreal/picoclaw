package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/sipeed/picoclaw/pkg/permission"
)

// The permissions belong to the running gateway: it asks the questions and stores what the
// user allowed. The launcher only passes on what the signed-in user does.
func (h *Handler) registerPermissionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/permissions", h.handlePermissionState)
	mux.HandleFunc("PUT /api/permissions/mode", h.handlePermissionChange)
	mux.HandleFunc("PUT /api/permissions/chat", h.handlePermissionChange)
	mux.HandleFunc("POST /api/permissions/questions/{id}", h.handlePermissionChange)
	mux.HandleFunc("DELETE /api/permissions/commands/{id}", h.handlePermissionChange)
}

// handlePermissionState answers {} without a gateway, because every page asks all the time.
func (h *Handler) handlePermissionState(w http.ResponseWriter, r *http.Request) {
	path := "/permissions/state?chat_id=" + url.QueryEscape(r.URL.Query().Get("chat_id"))
	body, status, err := h.callGateway(http.MethodGet, path, nil)
	var unavailable *gatewayUnavailableError
	if errors.As(err, &unavailable) {
		writeJSON(w, http.StatusOK, struct{}{})
		return
	}
	writePermissionAnswer(w, body, status, err)
}

func (h *Handler) handlePermissionChange(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		writeBrowserSettingsError(w, http.StatusBadRequest, "invalid_request", "Invalid request body.")
		return
	}
	path := "/permissions" + r.URL.EscapedPath()[len("/api/permissions"):]
	answer, status, err := h.callGateway(r.Method, path, body)
	if err == nil && status == http.StatusOK && r.Method == http.MethodPost {
		if err := h.keepWebsite(answer); err != nil {
			writeBrowserSettingsError(w, http.StatusInternalServerError, "save_failed",
				"Access was granted, but saving the website failed: "+err.Error())
			return
		}
	}
	writePermissionAnswer(w, answer, status, err)
}

// keepWebsite writes a website that was always allowed into the list of the browser tool.
func (h *Handler) keepWebsite(answer []byte) error {
	var result struct {
		Decision permission.Decision `json:"decision"`
		First    bool                `json:"first"`
		Question permission.Question `json:"question"`
	}
	if json.Unmarshal(answer, &result) != nil || !result.First ||
		result.Decision != permission.AllowAlways || result.Question.Kind != permission.Websites {
		return nil
	}
	for _, field := range result.Question.Fields {
		if field.Name == "website" {
			return h.persistBrowserDomain(field.Value)
		}
	}
	return nil
}

func writePermissionAnswer(w http.ResponseWriter, body []byte, status int, err error) {
	if err != nil {
		writeBrowserSettingsError(w, status, "gateway_unavailable", err.Error())
		return
	}
	writeRawBrowserSettingsJSON(w, status, body)
}
