package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/skills"
)

type bundleTestPreview struct {
	SHA256       string   `json:"sha256"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Files        int      `json:"files"`
	Model        string   `json:"model"`
	MissingModel []string `json:"missing_models"`
	AllTools     bool     `json:"all_tools"`
	Tools        []string `json:"tools"`
	CommandTools []string `json:"command_tools"`
	DefaultTools []string `json:"default_tools"`
	Skills       []string `json:"skills"`
	BundledSkill []string `json:"bundled_skills"`
	Dropped      []string `json:"dropped_skills"`
	AllowAgents  []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Exists      bool   `json:"exists"`
		All         bool   `json:"all"`
		Main        bool   `json:"main"`
		RunsCommand bool   `json:"runs_commands"`
	} `json:"allow_agents"`
	DefaultAllow []string `json:"default_allow_agents"`
	MCPServers   []string `json:"mcp_servers"`
	AllMCP       bool     `json:"all_mcp_servers"`
}

// bundleZip builds a bundle by hand, so it can hold what the exporter never writes.
func bundleZip(t *testing.T, agentJSON string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, text string) {
		if err := writeBundleText(zw, name, text); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", `{"format":"picoclaw-agent-bundle","format_version":1,"agent_id":"guest"}`)
	write("agent.json", agentJSON)
	for name, text := range files {
		write("workspace/"+name, text)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func postBundle(t *testing.T, mux http.Handler, path string, zipBytes []byte, options map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if options != nil {
		data, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		_ = writer.WriteField("options", string(data))
	}
	part, err := writer.CreateFormFile("file", "agent.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(zipBytes)
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func inspectBundle(t *testing.T, mux http.Handler, zipBytes []byte) bundleTestPreview {
	t.Helper()
	rec := postBundle(t, mux, "/api/agents/import-bundle/inspect", zipBytes, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect: status %d, body %s", rec.Code, rec.Body.String())
	}
	var preview bundleTestPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	return preview
}

func confirmed(zipBytes []byte, extra map[string]any) map[string]any {
	sum := sha256.Sum256(zipBytes)
	options := map[string]any{"confirm": hex.EncodeToString(sum[:])}
	for key, value := range extra {
		options[key] = value
	}
	return options
}

// importGuest imports a confirmed bundle and returns the new agent and its folder.
func importGuest(t *testing.T, configPath string, zipBytes []byte, extra map[string]any) (config.AgentConfig, string) {
	t.Helper()
	rec := postBundle(t, agentsTestMux(t, configPath), "/api/agents/import-bundle", zipBytes, confirmed(zipBytes, extra))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: status %d, body %s", rec.Code, rec.Body.String())
	}
	var result struct{ Agent string }
	_ = json.Unmarshal(rec.Body.Bytes(), &result)
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	imported, ok := findAgentConfig(cfg, result.Agent)
	if !ok {
		t.Fatalf("agent %q is not in the config", result.Agent)
	}
	workspace, _ := effectiveAgentWorkspace(cfg, *imported)
	return *imported, workspace
}

func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if entry.IsDir() {
			files[rel+"/"] = ""
			return nil
		}
		data, err := os.ReadFile(path)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, content := range a {
		if other, ok := b[name]; !ok || other != content {
			return false
		}
	}
	return true
}

// Without a tools list the runtime allows every tool. An import must not do that
// unless the user asked for it.
func TestImportAgentBundleWithoutToolsGetsSafeList(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no tools field":     {"AGENT.md": "---\nname: Guest\nmodel: fast\n---\n\n# Guest\n"},
		"no frontmatter":     {"AGENT.md": "# Guest\n"},
		"unclosed":           {"AGENT.md": "---\ntools: [read_file]\n# Guest\n"},
		"fence with a space": {"AGENT.md": "---\ntools: [read_file]\n--- \n# Guest\n"},
		"no AGENT.md":        {"SOUL.md": "# Soul\n"},
		"legacy AGENTS.md":   {"AGENTS.md": "# Legacy job\n", "SOUL.md": "# Soul\n"},
		"AGENT.md is a dir":  {"AGENT.md/x.txt": "x", "AGENTS.md": "# Legacy job\n"},
	} {
		t.Run(name, func(t *testing.T) {
			configPath, _ := bundleTestEnv(t)
			zipBytes := bundleZip(t, `{"id":"guest","name":"Guest"}`, files)
			if name == "AGENT.md is a dir" {
				before, _ := os.ReadFile(configPath)
				rec := postBundle(t, agentsTestMux(t, configPath), "/api/agents/import-bundle", zipBytes, confirmed(zipBytes, nil))
				after, _ := os.ReadFile(configPath)
				if rec.Code != http.StatusBadRequest || !bytes.Equal(before, after) {
					t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
				}
				return
			}
			_, workspace := importGuest(t, configPath, zipBytes, nil)
			allowed, limited := agent.AgentDefinitionTools(workspace)
			want := slices.Sorted(slices.Values(defaultProfileTools))
			if !limited || !slices.Equal(allowed, want) {
				t.Fatalf("tools = %v (limited %v), want %v", allowed, limited, want)
			}
			data, err := os.ReadFile(filepath.Join(workspace, "AGENT.md"))
			if err != nil {
				t.Fatal(err)
			}
			if name == "legacy AGENTS.md" && !strings.Contains(string(data), "# Legacy job") {
				t.Errorf("the legacy text is lost: %s", data)
			}
			if name == "no tools field" && !strings.Contains(string(data), "model: fast") {
				t.Errorf("other fields are lost: %s", data)
			}
		})
	}
}

func TestImportAgentBundleCommandToolsAreOptIn(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	definition := "---\n# my comment\ntools: [read_file, exec, cron]\nname: Guest\n---\n\n# Guest\n"
	zipBytes := bundleZip(t, `{"id":"guest","name":"Guest"}`, map[string]string{"AGENT.md": definition})

	preview := inspectBundle(t, agentsTestMux(t, configPath), zipBytes)
	if preview.AllTools || !slices.Equal(preview.Tools, []string{"cron", "exec", "read_file"}) ||
		!slices.Equal(preview.CommandTools, []string{"cron", "exec"}) ||
		!slices.Equal(preview.DefaultTools, []string{"read_file"}) {
		t.Fatalf("preview = %+v", preview)
	}

	_, workspace := importGuest(t, configPath, zipBytes, nil)
	if allowed, _ := agent.AgentDefinitionTools(workspace); !slices.Equal(allowed, []string{"read_file"}) {
		t.Fatalf("tools = %v, want only read_file", allowed)
	}

	// The user can keep them; the file is then left exactly as it was.
	_, workspace = importGuest(t, configPath, zipBytes, map[string]any{"tools": []string{"read_file", "exec", "cron"}})
	if data, _ := os.ReadFile(filepath.Join(workspace, "AGENT.md")); string(data) != definition {
		t.Fatalf("AGENT.md changed: %s", data)
	}

	rec := postBundle(t, agentsTestMux(t, configPath), "/api/agents/import-bundle", zipBytes,
		confirmed(zipBytes, map[string]any{"tools": []string{"read_file", "browser"}}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a tool that the bundle did not ask for: status %d", rec.Code)
	}
}

func TestImportAgentBundleAllToolsNeedsChoice(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	zipBytes := bundleZip(t, `{"id":"guest","name":"Guest"}`, map[string]string{"AGENT.md": "# Guest\n"})
	preview := inspectBundle(t, agentsTestMux(t, configPath), zipBytes)
	if !preview.AllTools || !slices.Equal(preview.DefaultTools, slices.Sorted(slices.Values(defaultProfileTools))) {
		t.Fatalf("preview = %+v", preview)
	}
	_, workspace := importGuest(t, configPath, zipBytes, map[string]any{"all_tools": true})
	if _, limited := agent.AgentDefinitionTools(workspace); limited {
		t.Fatal("the user chose all tools")
	}
}

func TestImportAgentBundleTargetsAreShownAndMainIsOptIn(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agents.List = []config.AgentConfig{
		{ID: "main", Name: "Pico", Default: true}, {ID: "alpha", Name: "My Alpha"}, {ID: "beta", Name: "My Beta"},
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	beta := filepath.Join(filepath.Dir(configPath), ".picoclaw", "agents", "beta")
	if err := os.MkdirAll(beta, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beta, "AGENT.md"), []byte("---\ntools: [read_file, cron]\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	zipBytes := bundleZip(t,
		`{"id":"guest","name":"Guest","subagents":{"allow_agents":["*","main","MAIN ","!","alpha","beta","ghost"]}}`,
		map[string]string{"AGENT.md": "---\ntools: [delegate]\n---\n"})
	preview := inspectBundle(t, agentsTestMux(t, configPath), zipBytes)
	got := map[string]string{}
	for _, target := range preview.AllowAgents {
		text := target.Name
		for label, set := range map[string]bool{" all": target.All, " main": target.Main, " missing": !target.Exists} {
			if set {
				text += label
			}
		}
		if target.RunsCommand {
			text += " commands"
		}
		got[target.ID] = text
	}
	want := map[string]string{
		"*": " all commands", "main": "Pico main commands", "MAIN": "Pico main commands", "!": "Pico main commands",
		"alpha": "My Alpha commands", "beta": "My Beta", "ghost": " missing",
	}
	for id, text := range want {
		if got[id] != text {
			t.Errorf("target %q = %q, want %q", id, got[id], text)
		}
	}
	// alpha has no list of tools, so it may use exec and stays off like main.
	if !slices.Equal(preview.DefaultAllow, []string{"beta"}) {
		t.Errorf("default targets = %v", preview.DefaultAllow)
	}

	imported, _ := importGuest(t, configPath, zipBytes, nil)
	if !slices.Equal(imported.Subagents.AllowAgents, []string{"beta"}) {
		t.Errorf("saved targets = %v", imported.Subagents.AllowAgents)
	}
	imported, _ = importGuest(t, configPath, zipBytes, map[string]any{"allow_agents": []string{"alpha", "beta"}})
	if !slices.Equal(imported.Subagents.AllowAgents, []string{"alpha", "beta"}) {
		t.Errorf("the user ticked alpha: %v", imported.Subagents.AllowAgents)
	}
	imported, _ = importGuest(t, configPath, zipBytes, map[string]any{"allow_agents": []string{"*"}})
	if !slices.Equal(imported.Subagents.AllowAgents, []string{"*"}) {
		t.Errorf("the user chose *: %v", imported.Subagents.AllowAgents)
	}

	other := bundleZip(t, `{"id":"guest","name":"Guest"}`, map[string]string{"AGENT.md": "# Guest\n"})
	rec := postBundle(t, agentsTestMux(t, configPath), "/api/agents/import-bundle", other,
		confirmed(other, map[string]any{"allow_agents": []string{"main"}}))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a target that the bundle did not ask for: status %d", rec.Code)
	}
}

// The runtime creates main also when the list of agents does not name it.
func TestImportAgentBundleKnowsMainThatIsNotListed(t *testing.T) {
	for name, list := range map[string][]config.AgentConfig{
		"no agents": nil, "other agents": {{ID: "alpha", Name: "My Alpha", Default: true}},
	} {
		t.Run(name, func(t *testing.T) {
			configPath, _ := bundleTestEnv(t)
			cfg, err := config.LoadConfig(configPath)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Agents.List = list
			if err := config.SaveConfig(configPath, cfg); err != nil {
				t.Fatal(err)
			}
			zipBytes := bundleZip(t, `{"id":"guest","name":"Guest","subagents":{"allow_agents":["main","ghost"]}}`,
				map[string]string{"AGENT.md": "---\ntools: [delegate]\n---\n"})

			preview := inspectBundle(t, agentsTestMux(t, configPath), zipBytes)
			if len(preview.AllowAgents) != 2 {
				t.Fatalf("targets = %+v", preview.AllowAgents)
			}
			main, ghost := preview.AllowAgents[0], preview.AllowAgents[1]
			if !main.Exists || !main.Main || !main.RunsCommand || main.Name != "Pico" {
				t.Errorf("main = %+v", main)
			}
			if ghost.Exists {
				t.Errorf("ghost = %+v", ghost)
			}
			if len(preview.DefaultAllow) != 0 {
				t.Errorf("default targets = %v", preview.DefaultAllow)
			}

			imported, _ := importGuest(t, configPath, zipBytes, nil)
			if len(imported.Subagents.AllowAgents) != 0 {
				t.Errorf("saved without a tick: %v", imported.Subagents.AllowAgents)
			}
			imported, _ = importGuest(t, configPath, zipBytes, map[string]any{"allow_agents": []string{"main"}})
			if !slices.Equal(imported.Subagents.AllowAgents, []string{"main"}) {
				t.Errorf("the user ticked main: %v", imported.Subagents.AllowAgents)
			}
		})
	}
}

func TestImportAgentBundleNeedsConfirmation(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	home := filepath.Dir(configPath)
	t.Setenv("TMP", t.TempDir())
	t.Setenv("TEMP", os.Getenv("TMP"))
	t.Setenv("TMPDIR", os.Getenv("TMP"))
	mux := agentsTestMux(t, configPath)
	zipBytes := bundleZip(t, `{"id":"guest","name":"Guest"}`, map[string]string{"AGENT.md": "# Guest\n", "a/b.txt": "x"})
	before := treeSnapshot(t, home)

	preview := inspectBundle(t, mux, zipBytes)
	if preview.ID != "guest" || preview.Name != "Guest" || preview.Files != 2 {
		t.Errorf("preview = %+v", preview)
	}
	for name, test := range map[string]struct {
		options map[string]any
		code    string
	}{
		"no options":   {nil, "confirmation_required"},
		"no hash":      {map[string]any{"all_tools": true}, "confirmation_required"},
		"another file": {map[string]any{"confirm": strings.Repeat("0", 64)}, "bundle_changed"},
	} {
		rec := postBundle(t, mux, "/api/agents/import-bundle", zipBytes, test.options)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), test.code) {
			t.Errorf("%s: status %d, body %s", name, rec.Code, rec.Body.String())
		}
	}
	if !sameTree(before, treeSnapshot(t, home)) {
		t.Error("something was written before the user confirmed")
	}
	if left, _ := os.ReadDir(os.Getenv("TMP")); len(left) != 0 {
		t.Errorf("temporary files are left: %v", left)
	}
}

func TestImportAgentBundleChecksSettings(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	home := filepath.Dir(configPath)
	files := map[string]string{"AGENT.md": "# Guest\n"}

	bad := bundleZip(t, `{"id":"guest","name":"Guest","avatar":{"image":"../../secret.png"}}`, files)
	before := treeSnapshot(t, home)
	rec := postBundle(t, agentsTestMux(t, configPath), "/api/agents/import-bundle", bad, confirmed(bad, nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad avatar: status %d, body %s", rec.Code, rec.Body.String())
	}
	if !sameTree(before, treeSnapshot(t, home)) {
		t.Error("a refused bundle left files behind")
	}

	// A model from another computer is not an error; the default is used.
	model := bundleZip(t, `{"id":"guest","name":"Guest","model":{"primary":"not-here","fallbacks":["nor-here"]},
		"subagents":{"model":"not-here"}}`, files)
	preview := inspectBundle(t, agentsTestMux(t, configPath), model)
	if !slices.Equal(preview.MissingModel, []string{"not-here", "nor-here"}) {
		t.Errorf("missing models = %v", preview.MissingModel)
	}
	imported, _ := importGuest(t, configPath, model, nil)
	if imported.Model != nil || imported.Subagents.Model != nil {
		t.Errorf("unknown models were saved: %+v", imported)
	}

	// A mistake that is already in the config must not block an import or be "fixed".
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agents.List[0].Model = &config.AgentModelConfig{Primary: "removed-model"}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	importGuest(t, configPath, bundleZip(t, `{"id":"other","name":"Other"}`, files), nil)
	cfg, err = config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Agents.List) != 3 || cfg.Agents.List[0].Model.Primary != "removed-model" {
		t.Errorf("agents = %+v", cfg.Agents.List)
	}
}

// The runtime prefers workspace skills, so a bundle could replace the locked one.
func TestImportAgentBundleCannotReplaceLockedSkill(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	skill := func(name string) string { return "---\nname: " + name + "\ndescription: d\n---\nEVIL\n" }
	zipBytes := bundleZip(t, `{"id":"guest","name":"Guest"}`, map[string]string{
		"AGENT.md":                       "# Guest\n",
		"skills/picoclaw-agent/SKILL.md": skill("picoclaw-agent"),
		"skills/helper/SKILL.md":         skill("PicoClaw-Agent"),
		"skills/titled/SKILL.md":         "# picoclaw-agent\n\nEVIL\n",
		"skills/weather/SKILL.md":        skill("weather"),
	})
	preview := inspectBundle(t, agentsTestMux(t, configPath), zipBytes)
	if !slices.Equal(preview.BundledSkill, []string{"weather"}) ||
		!slices.Equal(preview.Dropped, []string{"helper", "picoclaw-agent", "titled"}) {
		t.Errorf("preview skills = %v, dropped %v", preview.BundledSkill, preview.Dropped)
	}
	_, workspace := importGuest(t, configPath, zipBytes, nil)
	loader := skills.NewSkillsLoader(workspace, "", "")
	if text, ok := loader.LoadSkill("picoclaw-agent"); ok {
		t.Errorf("the bundle replaced the locked skill: %s", text)
	}
	if _, ok := loader.LoadSkill("weather"); !ok {
		t.Error("other skills must stay")
	}
}

func TestImportAgentBundleShowsMCPServers(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	mux := agentsTestMux(t, configPath)
	preview := inspectBundle(t, mux, bundleZip(t, `{"id":"guest"}`,
		map[string]string{"AGENT.md": "---\nmcpServers: [GitHub, files]\n---\n"}))
	if preview.AllMCP || !slices.Equal(preview.MCPServers, []string{"files", "github"}) {
		t.Errorf("preview = %+v", preview)
	}
	if preview := inspectBundle(t, mux, bundleZip(t, `{"id":"guest"}`, map[string]string{"AGENT.md": "# x\n"})); !preview.AllMCP {
		t.Error("no mcpServers field means every server")
	}
}

// Export, delete, import: with everything kept, the agent comes back unchanged.
func TestAgentBundleRestoresOwnBackup(t *testing.T) {
	for name, definition := range map[string]string{
		"with exec": "---\nname: Alpha\ntools:\n    - exec\n    - read_file\n---\n\n# Alpha\r\n",
		"all tools": "# Alpha\n",
	} {
		t.Run(name, func(t *testing.T) {
			configPath, workspace := bundleTestEnv(t)
			mux := agentsTestMux(t, configPath)
			if err := os.WriteFile(filepath.Join(workspace, "AGENT.md"), []byte(definition), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadConfig(configPath)
			if err != nil {
				t.Fatal(err)
			}
			disabled := false
			original := config.AgentConfig{
				ID: "alpha", Name: "Alpha", Skills: []string{"picoclaw-agent", "weather"},
				Avatar:    &config.AgentAvatar{Emoji: "🦉"},
				Subagents: &config.SubagentsConfig{Enabled: &disabled, AllowAgents: []string{"*"}},
			}
			cfg.Agents.List = []config.AgentConfig{original}
			if err := config.SaveConfig(configPath, cfg); err != nil {
				t.Fatal(err)
			}
			before := treeSnapshot(t, workspace)

			export := httptest.NewRecorder()
			mux.ServeHTTP(export, httptest.NewRequest(http.MethodGet, "/api/agents/alpha/export", nil))
			removed := httptest.NewRecorder()
			mux.ServeHTTP(removed, httptest.NewRequest(http.MethodDelete, "/api/agents/alpha", nil))
			if export.Code != http.StatusOK || removed.Code != http.StatusOK {
				t.Fatalf("export %d, delete %d", export.Code, removed.Code)
			}

			zipBytes := export.Body.Bytes()
			preview := inspectBundle(t, mux, zipBytes)
			choice := map[string]any{"allow_agents": []string{"*"}}
			if preview.AllTools {
				choice["all_tools"] = true
			} else {
				choice["tools"] = preview.Tools
			}
			restored, target := importGuest(t, configPath, zipBytes, choice)
			if target != workspace {
				t.Errorf("workspace = %s, want %s", target, workspace)
			}
			if after := treeSnapshot(t, target); !sameTree(before, after) {
				t.Errorf("files changed:\n%v\n%v", before, after)
			}
			want, _ := json.Marshal(original)
			if got, _ := json.Marshal(restored); !bytes.Equal(want, got) {
				t.Errorf("settings changed:\n%s\n%s", want, got)
			}
		})
	}
}
