package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestCloseIncognitoAsksTheGateway(t *testing.T) {
	e := newDeletionEnv(t)
	const path = "/api/incognito/ghost/close"
	if rec := e.request(http.MethodPost, path, `{}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"closed":true`) {
		t.Errorf("without a gateway = %d %s, want closed", rec.Code, rec.Body)
	}
	if rec := e.request(http.MethodPost, path, ``); rec.Code != http.StatusBadRequest {
		t.Errorf("no body = %d", rec.Code)
	}
	busy := false
	e.fakeGateway(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ChatID   string `json:"chat_id"`
			StopWork bool   `json:"stop_work"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if r.URL.Path != "/sessions/close-incognito" || request.ChatID != "ghost" {
			t.Errorf("request = %s %+v", r.URL.Path, request)
		}
		if busy {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "still_running", "error": "still busy"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"closed": request.StopWork})
	})
	if rec := e.request(http.MethodPost, path, `{}`); !strings.Contains(rec.Body.String(), `"closed":false`) {
		t.Errorf("working chat = %d %s", rec.Code, rec.Body)
	}
	if rec := e.request(http.MethodPost, path, `{"stop_work":true}`); !strings.Contains(rec.Body.String(), `"closed":true`) {
		t.Errorf("stopped chat = %d %s", rec.Code, rec.Body)
	}
	busy = true
	if rec := e.request(http.MethodPost, path, `{"stop_work":true}`); rec.Code != http.StatusConflict {
		t.Errorf("busy = %d", rec.Code)
	}
}
