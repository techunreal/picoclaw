package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/cron"
)

type fakeForgetter struct {
	calls []string
	err   error
}

func (f *fakeForgetter) ForgetSessions(_ context.Context, keys []string) error {
	f.calls = append(f.calls, "sessions "+strings.Join(keys, ","))
	return f.err
}

func (f *fakeForgetter) ForgetAgent(_ context.Context, id string) error {
	f.calls = append(f.calls, "agent "+id)
	return f.err
}

func (f *fakeForgetter) CloseIncognitoChat(_ context.Context, channel, chatID string, stopWork bool) (bool, error) {
	f.calls = append(f.calls, fmt.Sprintf("close %s %s %v", channel, chatID, stopWork))
	return stopWork, f.err
}

func (f *fakeForgetter) UndoFileChange(
	_ context.Context, chatID string, keys []string, id string,
) (agentfiles.View, error) {
	f.calls = append(f.calls, fmt.Sprintf("undo %s %v %s", chatID, keys, id))
	return agentfiles.View{ID: id, Undone: true}, f.err
}

func TestUndoChangeAPI(t *testing.T) {
	loop := &fakeForgetter{}
	call := func(token string) *httptest.ResponseRecorder {
		handler := &sessionsAPIHandler{loop: loop, token: "secret"}
		req := httptest.NewRequest(http.MethodPost, "/sessions/undo-change",
			strings.NewReader(`{"chat_id":"a","keys":["k"],"change_id":"c"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := call("wrong"); rec.Code != http.StatusUnauthorized || len(loop.calls) != 0 {
		t.Errorf("without the token = %d, calls %v", rec.Code, loop.calls)
	}
	if rec := call("secret"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"undone":true`) {
		t.Errorf("undo = %d %s", rec.Code, rec.Body)
	}
	if loop.calls[0] != "undo pico:a [k] c" {
		t.Errorf("call = %s", loop.calls[0])
	}
	for err, want := range map[error]string{
		agentfiles.ErrNoChange: "not_found", agentfiles.ErrChangedSince: "changed_since", agentfiles.ErrNotKept: "not_kept",
		agentfiles.ErrNoVersion: "version_gone", agentfiles.ErrBusy: "busy", context.Canceled: "undo_failed",
	} {
		loop.err = fmt.Errorf("wrapped: %w", err)
		if rec := call("secret"); rec.Code < 400 || !strings.Contains(rec.Body.String(), `"code":"`+want+`"`) {
			t.Errorf("%v = %d %s", err, rec.Code, rec.Body)
		}
	}
}

func TestCloseIncognitoAPI(t *testing.T) {
	loop := &fakeForgetter{}
	call := func(body string) *httptest.ResponseRecorder {
		handler := &sessionsAPIHandler{loop: loop, token: "secret"}
		req := httptest.NewRequest(http.MethodPost, "/sessions/close-incognito", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(`{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no chat = %d", rec.Code)
	}
	if rec := call(`{"chat_id":"a"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"closed":false`) {
		t.Errorf("working chat = %d %s", rec.Code, rec.Body)
	}
	if rec := call(`{"chat_id":"a","stop_work":true}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"closed":true`) {
		t.Errorf("stopped chat = %d %s", rec.Code, rec.Body)
	}
	loop.err = agent.ErrSessionBusy
	if rec := call(`{"chat_id":"a","stop_work":true}`); rec.Code != http.StatusConflict {
		t.Errorf("busy = %d", rec.Code)
	}
	if got := loop.calls[0]; got != "close pico pico:a false" {
		t.Errorf("call = %s", got)
	}
}

func TestSessionsAPI(t *testing.T) {
	service := cron.NewCronService(filepath.Join(t.TempDir(), "jobs.json"), nil)
	every := int64(3_600_000)
	for _, owner := range []string{"Research", "main", ""} {
		if _, err := service.AddJobWithPayload("job", cron.CronSchedule{Kind: "every", EveryMS: &every},
			cron.CronPayload{Message: "m", AgentID: owner}); err != nil {
			t.Fatal(err)
		}
	}
	loop := &fakeForgetter{}
	call := func(method, path, token, body string) *httptest.ResponseRecorder {
		handler := &sessionsAPIHandler{loop: loop, cron: service, token: "secret"}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := call(http.MethodPost, "/sessions/forget", "wrong", `{"keys":["a"]}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token = %d", rec.Code)
	}
	if rec := call(http.MethodGet, "/sessions/forget", "secret", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/sessions/forget-agent", "secret", `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no agent = %d", rec.Code)
	}
	if len(loop.calls) != 0 {
		t.Fatalf("refused requests reached the agent loop: %v", loop.calls)
	}
	loop.err = fmt.Errorf("wrapped: %w", agent.ErrSessionBusy)
	if rec := call(http.MethodPost, "/sessions/forget-agent", "secret", `{"agent_id":"research"}`); rec.Code != http.StatusConflict {
		t.Errorf("busy = %d", rec.Code)
	}
	if len(service.ListJobs(true)) != 3 {
		t.Error("tasks were removed although the agent is still busy")
	}
	loop.err = nil
	if rec := call(http.MethodPost, "/sessions/forget", "secret", `{"keys":["a","b"]}`); rec.Code != http.StatusOK {
		t.Errorf("forget = %d", rec.Code)
	}
	rec := call(http.MethodPost, "/sessions/forget-agent", "secret", `{"agent_id":"research"}`)
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"`) != 4 {
		t.Errorf("forget agent = %d %s, want one task ID", rec.Code, rec.Body)
	}
	if len(service.ListJobs(true)) != 2 {
		t.Error("the task of the agent stays, or others are gone")
	}
	if got := strings.Join(loop.calls, "; "); got != "agent research; sessions a,b; agent research" {
		t.Errorf("calls = %s", got)
	}
}
