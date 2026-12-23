package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sipeed/picoclaw/pkg/agent"
)

func importProfileOver(
	t *testing.T, definition, profile string, fields map[string]string,
) (*httptest.ResponseRecorder, string) {
	t.Helper()
	configPath, workspace := bundleTestEnv(t)
	if err := os.WriteFile(filepath.Join(workspace, "AGENT.md"), []byte(definition), 0o644); err != nil {
		t.Fatal(err)
	}
	form := map[string]string{"agent": `{"id":"alpha","name":"Alpha"}`, "overwrite": "true"}
	for key, value := range fields {
		form[key] = value
	}
	body, contentType := profileMultipartBody(t, form, []profileUploadFile{{path: "p/AGENT.md", content: profile}})
	req := httptest.NewRequest(http.MethodPost, "/api/agents/import", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	agentsTestMux(t, configPath).ServeHTTP(rec, req)
	return rec, workspace
}

// Importing a profile over an agent must not change its tools without a question.
func TestImportProfileKeepsToolsOfExistingAgent(t *testing.T) {
	const restricted = "---\ntools: [read_file, message]\n---\nold\n"
	for name, test := range map[string]struct {
		current, profile string
		limited          bool
		want             []string
	}{
		"profile without tools": {restricted, "# New\n", true, []string{"message", "read_file"}},
		"profile asks for exec": {restricted, "---\ntools: [exec, cron]\n---\n# New\n", true, []string{"message", "read_file"}},
		"no tools at all":       {"---\ntools: []\n---\n", "# New\n", true, nil},
		"broken frontmatter":    {"---\ntools: [read_file\n---\n", "# New\n", true, nil},
		"no limit stays":        {"# Old\n", "---\ntools: [read_file]\n---\n# New\n", false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			rec, workspace := importProfileOver(t, test.current, test.profile, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
			}
			allowed, limited := agent.AgentDefinitionTools(workspace)
			if limited != test.limited || !slices.Equal(allowed, test.want) {
				t.Errorf("tools = %v (limited %v), want %v (limited %v)", allowed, limited, test.want, test.limited)
			}
			data, _ := os.ReadFile(filepath.Join(workspace, "AGENT.md"))
			if len(data) == 0 || string(data) == test.current {
				t.Error("the profile was not written")
			}
		})
	}
}

func TestImportProfileToolChangeNeedsConfirmation(t *testing.T) {
	const restricted = "---\ntools: [read_file, message]\n---\nold\n"
	type change struct {
		Code           string
		Added, Removed []string
		AllToolsBefore bool `json:"all_tools_before"`
	}
	rec, workspace := importProfileOver(t, restricted, "# New\n", map[string]string{"tools": `["read_file","exec"]`})
	var answer change
	_ = json.Unmarshal(rec.Body.Bytes(), &answer)
	if rec.Code != http.StatusConflict || answer.Code != "tools_change" || answer.AllToolsBefore ||
		!slices.Equal(answer.Added, []string{"exec"}) || !slices.Equal(answer.Removed, []string{"message"}) {
		t.Errorf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if data, _ := os.ReadFile(filepath.Join(workspace, "AGENT.md")); string(data) != restricted {
		t.Error("the file changed before the user confirmed")
	}

	rec, workspace = importProfileOver(t, restricted, "# New\n",
		map[string]string{"tools": `["read_file","exec"]`, "confirm_tools": "true"})
	if allowed, _ := agent.AgentDefinitionTools(workspace); rec.Code != http.StatusOK ||
		!slices.Equal(allowed, []string{"exec", "read_file"}) {
		t.Errorf("confirmed: status %d, tools %v", rec.Code, allowed)
	}

	// The same list in another order is no change.
	rec, _ = importProfileOver(t, restricted, "# New\n", map[string]string{"tools": `["message","read_file"]`})
	if rec.Code != http.StatusOK {
		t.Errorf("same tools: status %d, body %s", rec.Code, rec.Body.String())
	}

	rec, _ = importProfileOver(t, "# Old\n", "# New\n", map[string]string{"tools": `["read_file"]`})
	answer = change{}
	_ = json.Unmarshal(rec.Body.Bytes(), &answer)
	if rec.Code != http.StatusConflict || !answer.AllToolsBefore {
		t.Errorf("limit an unlimited agent: status %d, body %s", rec.Code, rec.Body.String())
	}
}

// A new agent only gets exec or cron when the user picked them.
func TestImportNewProfileCommandToolsAreOptIn(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	files := []profileUploadFile{{path: "p/AGENT.md", content: "---\ntools: [read_file, exec, cron]\n---\n# New\n"}}
	for id, test := range map[string]struct {
		tools string
		want  []string
	}{
		"silent": {"", []string{"read_file"}},
		"chosen": {`["read_file","exec","cron"]`, []string{"cron", "exec", "read_file"}},
	} {
		fields := map[string]string{"agent": `{"id":"` + id + `"}`}
		if test.tools != "" {
			fields["tools"] = test.tools
		}
		body, contentType := profileMultipartBody(t, fields, files)
		req := httptest.NewRequest(http.MethodPost, "/api/agents/import", body)
		req.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		agentsTestMux(t, configPath).ServeHTTP(rec, req)
		workspace := filepath.Join(filepath.Dir(configPath), ".picoclaw", "agents", id)
		if allowed, _ := agent.AgentDefinitionTools(workspace); rec.Code != http.StatusOK || !slices.Equal(allowed, test.want) {
			t.Errorf("%s: status %d, tools %v, want %v", id, rec.Code, allowed, test.want)
		}
	}
}

func TestAgentsListShowsTools(t *testing.T) {
	configPath, workspace := bundleTestEnv(t)
	mux := agentsTestMux(t, configPath)
	read := func() (bool, []string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/agents", nil))
		var list struct {
			Agents []struct {
				AllTools bool `json:"all_tools"`
				Tools    []string
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Agents) == 0 {
			t.Fatalf("list: %v %s", err, rec.Body.String())
		}
		return list.Agents[0].AllTools, list.Agents[0].Tools
	}
	if all, _ := read(); !all {
		t.Error("no tools field means all tools")
	}
	if err := os.WriteFile(filepath.Join(workspace, "AGENT.md"), []byte("---\ntools: [exec]\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if all, list := read(); all || !slices.Equal(list, []string{"exec"}) {
		t.Errorf("tools = %v, all %v", list, all)
	}
}
