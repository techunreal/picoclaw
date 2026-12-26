package gateway

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/permission"
)

type fakePermissions struct {
	calls []string
	open  bool
}

func (f *fakePermissions) add(parts ...string) { f.calls = append(f.calls, strings.Join(parts, " ")) }

func (f *fakePermissions) PermissionState(channel, chatID string) agent.PermissionState {
	f.add("state", channel, chatID)
	return agent.PermissionState{Mode: permission.Normal}
}

func (f *fakePermissions) AnswerQuestion(id string, answer permission.Answer) (
	permission.Question, permission.Decision, bool, bool,
) {
	f.add("answer", id, string(answer.Decision))
	return permission.Question{ID: id}, answer.Decision, true, f.open
}

func (f *fakePermissions) SetPermissionMode(mode permission.Mode) error {
	f.add("mode", string(mode))
	return nil
}
func (f *fakePermissions) RemoveAllowedCommand(id string) error { f.add("remove", id); return nil }
func (f *fakePermissions) RevokeChatCommands(_, chatID string)  { f.add("revoke", chatID) }
func (f *fakePermissions) SetNextAnswerAllowed(_, chatID string, on bool) {
	f.add("next", chatID, map[bool]string{true: "on", false: "off"}[on])
}

func TestPermissionsAPI(t *testing.T) {
	for _, test := range []struct {
		method, path, body string
		token              string
		status             int
		calls              []string
	}{
		{"GET", "state?chat_id=a", "", "secret", 200, []string{"state pico pico:a"}},
		{"GET", "state", "", "secret", 200, []string{"state pico "}},
		{"GET", "state", "", "wrong", 401, nil},
		{"POST", "questions/q1", `{"decision":"once"}`, "", 401, nil},
		{"POST", "questions/q1", `{"decision":"once"}`, "secret", 200, []string{"answer q1 once"}},
		{"GET", "questions/q1", "", "secret", 404, nil},
		{"PUT", "mode", `{"mode":"restricted"}`, "secret", 200, []string{"mode restricted"}},
		{"PUT", "mode", `{"mode":"other"}`, "secret", 400, nil},
		{"PUT", "mode", `{`, "secret", 400, nil},
		{"PUT", "chat", `{"chat_id":"a","commands":false}`, "secret", 200, []string{"revoke pico:a"}},
		{"PUT", "chat", `{"chat_id":"a","commands":true}`, "secret", 200, nil},
		{"PUT", "chat", `{"chat_id":"a","next_answer":true}`, "secret", 200, []string{"next pico:a on"}},
		{"PUT", "chat", `{"next_answer":true}`, "secret", 400, nil},
		{"DELETE", "commands/c1", "", "secret", 200, []string{"remove c1"}},
	} {
		loop := &fakePermissions{open: true}
		request := httptest.NewRequest(test.method, "/permissions/"+test.path, strings.NewReader(test.body))
		request.Header.Set("Authorization", "Bearer "+test.token)
		answer := httptest.NewRecorder()
		(&permissionsAPIHandler{loop: loop, token: "secret"}).ServeHTTP(answer, request)
		if answer.Code != test.status || !slices.Equal(loop.calls, test.calls) {
			t.Errorf("%s %s %s: %d, calls %q", test.method, test.path, test.body, answer.Code, loop.calls)
		}
	}
	answer := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/permissions/questions/old", strings.NewReader(`{"decision":"once"}`))
	request.Header.Set("Authorization", "Bearer secret")
	(&permissionsAPIHandler{loop: &fakePermissions{}, token: "secret"}).ServeHTTP(answer, request)
	if answer.Code != http.StatusNotFound {
		t.Errorf("a closed question: %d", answer.Code)
	}
}
