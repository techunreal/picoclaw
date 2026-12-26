package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/sipeed/picoclaw/web/backend/browsersession"
	"github.com/sipeed/picoclaw/web/backend/middleware"
)

// The answers name a browser by an ID that is made only for this list. Neither the key
// of a sign-in nor its hash leaves the launcher.

type browserSessionJSON struct {
	browsersession.Session
	Current bool `json:"current"`
}

type browserSessionsJSON struct {
	Sessions []browserSessionJSON `json:"sessions"`
	// OlderSignInsUntil is set while browsers may still have the shared key of 0.1.69.
	OlderSignInsUntil *time.Time `json:"older_sign_ins_until"`
	AutoSignIn        bool       `json:"auto_sign_in"`
	MaxNameLength     int        `json:"max_name_length"`
	// OpenOnThisComputer is about this request, not about where the browser was used before.
	OpenOnThisComputer bool `json:"open_on_this_computer"`
	// OthersIncludeThisComputer tells what signing out all others does to AutoSignIn.
	OthersIncludeThisComputer bool `json:"others_include_this_computer"`
}

func (h *launcherAuthHandlers) registerBrowserSessions(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/sessions", h.handleListSessions)
	mux.HandleFunc("PATCH /api/auth/sessions/{id}", h.handleRenameSession)
	mux.HandleFunc("DELETE /api/auth/sessions/{id}", h.handleSignOutSession)
	mux.HandleFunc("POST /api/auth/sessions/sign-out-others", h.handleSignOutOthers)
	mux.HandleFunc("POST /api/auth/sessions/sign-out-all", h.handleSignOutAll)
}

// caller answers with 401 itself when the request did not come from a signed-in browser.
func (h *launcherAuthHandlers) caller(w http.ResponseWriter, r *http.Request) (browsersession.Caller, bool) {
	w.Header().Set("Cache-Control", "no-store")
	caller, ok := browsersession.CallerOf(r.Context())
	if !ok {
		writeBrowserSettingsJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	return caller, ok
}

func (h *launcherAuthHandlers) handleListSessions(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.caller(w, r)
	if !ok {
		return
	}
	list := h.signIns.Store.List()
	answer := browserSessionsJSON{
		Sessions:      make([]browserSessionJSON, 0, len(list.Sessions)),
		AutoSignIn:    list.AutoSignIn,
		MaxNameLength: browsersession.MaxNameLength,

		OpenOnThisComputer:        middleware.FromThisComputer(r),
		OthersIncludeThisComputer: h.signIns.Store.OthersIncludeThisComputer(caller),
	}
	if !list.SharedKeyUntil.IsZero() {
		answer.OlderSignInsUntil = &list.SharedKeyUntil
	}
	for _, session := range list.Sessions {
		answer.Sessions = append(answer.Sessions, browserSessionJSON{
			Session: session, Current: session.ID == caller.ID,
		})
	}
	writeBrowserSettingsJSON(w, http.StatusOK, answer)
}

func (h *launcherAuthHandlers) handleRenameSession(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.caller(w, r); !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeBrowserSettingsJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	session, err := h.signIns.Store.Rename(r.PathValue("id"), body.Name)
	switch {
	case errors.Is(err, browsersession.ErrNotFound):
		writeBrowserSettingsJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case err != nil && session.ID == "":
		writeBrowserSettingsJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case err != nil:
		writeBrowserSettingsJSON(w, http.StatusInternalServerError,
			map[string]string{"error": "The name could not be saved: " + err.Error()})
	default:
		writeBrowserSettingsJSON(w, http.StatusOK, session)
	}
}

func (h *launcherAuthHandlers) handleSignOutSession(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	h.answerSignOut(w, r, h.signIns.Store.SignOut(id, caller), id == caller.ID)
}

func (h *launcherAuthHandlers) handleSignOutOthers(w http.ResponseWriter, r *http.Request) {
	if caller, ok := h.caller(w, r); ok {
		h.answerSignOut(w, r, h.signIns.Store.SignOutOthers(caller), false)
	}
}

func (h *launcherAuthHandlers) handleSignOutAll(w http.ResponseWriter, r *http.Request) {
	if caller, ok := h.caller(w, r); ok {
		h.answerSignOut(w, r, h.signIns.Store.SignOutAll(caller), true)
	}
}

func (h *launcherAuthHandlers) answerSignOut(w http.ResponseWriter, r *http.Request, err error, self bool) {
	if self {
		h.signIns.ForgetSession(w, r)
	}
	switch {
	case errors.Is(err, browsersession.ErrNotFound):
		writeBrowserSettingsJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case err != nil:
		writeBrowserSettingsJSON(w, http.StatusInternalServerError, map[string]string{"error": notSavedText + err.Error()})
	default:
		writeBrowserSettingsJSON(w, http.StatusOK, map[string]any{"signed_out": self})
	}
}

const notSavedText = "Signed out, but this could not be saved. " +
	"It would be undone when PicoClaw starts again: "
