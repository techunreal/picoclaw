package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/tools"
)

const guardedAgentFile = `---
name: Low
tools: [read_file, write_file, edit_file, append_file]
mcpServers: [docs]
---
Be kind.
`

// newGuardTestAgent creates the agent "low" next to the main workspace. Without
// content it has no AGENT.md.
func newGuardTestAgent(t *testing.T, content string, restrict bool) (agent *AgentInstance, root, workspace string) {
	t.Helper()
	root = t.TempDir()
	workspace = filepath.Join(root, "agents", "low")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(root, "workspace")
	cfg.Agents.Defaults.RestrictToWorkspace = restrict
	cfg.Agents.Defaults.ModelName = "test-model"
	cfg.Agents.List = []config.AgentConfig{{ID: "low"}, {ID: "other"}}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		writeTestFile(t, filepath.Join(workspace, "AGENT.md"), content)
	}
	agent = NewAgentInstance(&cfg.Agents.List[0], &cfg.Agents.Defaults, cfg, &mockProvider{})
	t.Cleanup(func() { _ = agent.Close() })
	return agent, root, workspace
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func overwriteFile(agent *AgentInstance, path, content string) *tools.ToolResult {
	return agent.Tools.Execute(context.Background(), "write_file",
		map[string]any{"path": path, "content": content, "overwrite": true})
}

func editAgentFile(agent *AgentInstance, from, to string) *tools.ToolResult {
	return agent.Tools.Execute(context.Background(), "edit_file",
		map[string]any{"path": "AGENT.md", "old_text": from, "new_text": to})
}

// linkFolder links two folders without special rights: with a junction on Windows
// and a symbolic link elsewhere.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

func TestFileTools_CannotWidenAgentPermissions(t *testing.T) {
	const allTools = "tools: [read_file, write_file, edit_file, append_file]"
	for name, change := range map[string][2]string{
		"tool list removed":   {allTools + "\n", ""},
		"tool added":          {"append_file]", "append_file, exec]"},
		"tool replaced":       {allTools, "tools: [exec]"},
		"MCP list removed":    {"mcpServers: [docs]\n", ""},
		"MCP server added":    {"[docs]", "[docs, shell]"},
		"frontmatter removed": {"---\nname", "name"},
		"frontmatter broken":  {"name: Low", "name: Low: high"},
	} {
		t.Run(name, func(t *testing.T) {
			agent, _, workspace := newGuardTestAgent(t, guardedAgentFile, true)
			result := editAgentFile(agent, change[0], change[1])
			if !result.IsError || !strings.Contains(result.ForLLM, "Web UI") {
				t.Errorf("want a refusal that points to the Web UI, got: %s", result.ForLLM)
			}
			if got := readTestFile(t, filepath.Join(workspace, "AGENT.md")); got != guardedAgentFile {
				t.Errorf("AGENT.md changed to:\n%s", got)
			}
		})
	}
}

func TestFileTools_CannotWidenAgentPermissionsUnderAnotherName(t *testing.T) {
	for _, restrict := range []bool{true, false} {
		names := []string{"AGENT.md", "./AGENT.md", "sub/../AGENT.md", "self/AGENT.md"}
		if runtime.GOOS == "windows" {
			names = append(names, "agent.md", "Agent.MD", "AGENT.md.", "AGENT.md ", "AGENT.md. .", "AGENT.md::$DATA", `.\AGENT.md`)
		}
		for _, name := range names {
			agent, _, workspace := newGuardTestAgent(t, guardedAgentFile, restrict)
			linkFolder(t, workspace, filepath.Join(workspace, "self"))
			path := name
			if !restrict {
				// A plain join: filepath.Join would tidy the name up.
				path = workspace + string(filepath.Separator) + name
			}
			for _, tool := range []string{"write_file", "edit_file"} {
				args := map[string]any{"path": path, "content": "Be free.\n", "overwrite": true}
				if tool == "edit_file" {
					args = map[string]any{"path": path, "old_text": "append_file]", "new_text": "append_file, exec]"}
				}
				result := agent.Tools.Execute(context.Background(), tool, args)
				if !result.IsError {
					t.Errorf("restrict=%v: %s on %q was allowed", restrict, tool, name)
				}
				if got := readTestFile(t, filepath.Join(workspace, "AGENT.md")); got != guardedAgentFile {
					t.Fatalf("restrict=%v: %s on %q changed AGENT.md to:\n%s", restrict, tool, name, got)
				}
			}
		}
	}
}

// Without the workspace restriction an agent reaches the files of the others too.
func TestFileTools_CannotWidenAnotherAgent(t *testing.T) {
	agent, root, _ := newGuardTestAgent(t, guardedAgentFile, false)
	for _, target := range []string{
		filepath.Join(root, "agents", "other", "AGENT.md"),
		filepath.Join(root, "workspace", "AGENT.md"),
	} {
		writeTestFile(t, target, guardedAgentFile)
		if result := overwriteFile(agent, target, "Be free.\n"); !result.IsError {
			t.Errorf("%s was widened", target)
		}
		if got := readTestFile(t, target); got != guardedAgentFile {
			t.Errorf("%s changed to:\n%s", target, got)
		}
	}
}

func TestFileTools_MayEditAgentFileWithoutMorePermissions(t *testing.T) {
	agent, _, workspace := newGuardTestAgent(t, guardedAgentFile, true)
	for name, change := range map[string][2]string{
		"text":         {"Be kind.", "Be kind and brief."},
		"other fields": {"name: Low", "name: Lower\ndescription: Helps"},
		"fewer tools":  {"[read_file, write_file, edit_file, append_file]", "[edit_file, READ_FILE, append_file]"},
		"no MCP":       {"[docs]", "[]"},
	} {
		if result := editAgentFile(agent, change[0], change[1]); result.IsError {
			t.Errorf("%s: %s", name, result.ForLLM)
		}
	}
	result := agent.Tools.Execute(context.Background(), "append_file",
		map[string]any{"path": "AGENT.md", "content": "Always say hello.\n"})
	if result.IsError {
		t.Errorf("append: %s", result.ForLLM)
	}
	allowed, limited := AgentDefinitionTools(workspace)
	if !limited || strings.Join(allowed, " ") != "append_file edit_file read_file" {
		t.Errorf("tools = %v, limited = %v", allowed, limited)
	}
	got := readTestFile(t, filepath.Join(workspace, "AGENT.md"))
	if !strings.Contains(got, "Be kind and brief.") || !strings.Contains(got, "Always say hello.") {
		t.Errorf("AGENT.md:\n%s", got)
	}
}

// Files that only look like the definition of an agent are not limited, so that a
// new agent can be prepared and project folders can have their own AGENT.md.
func TestFileTools_MayWriteOtherAgentFiles(t *testing.T) {
	const wide = "---\nname: New\ntools: [exec]\n---\nHi\n"
	agent, root, workspace := newGuardTestAgent(t, guardedAgentFile, false)
	for _, path := range []string{
		filepath.Join(root, "agents", "brand-new", "AGENT.md"),
		filepath.Join(workspace, "project", "AGENT.md"),
		filepath.Join(root, "agents", "other", "AGENT.md"), // known, but has no file yet
	} {
		if result := overwriteFile(agent, path, wide); result.IsError {
			t.Errorf("%s: %s", path, result.ForLLM)
		}
	}
}

// The runtime reads AGENTS.md only when there is no AGENT.md, and never takes
// limits from it. So it can neither lift the limits of AGENT.md nor hold any.
func TestFileTools_LegacyAgentsFile(t *testing.T) {
	agent, _, workspace := newGuardTestAgent(t, guardedAgentFile, true)
	if result := overwriteFile(agent, "AGENTS.md", "Be free.\n"); result.IsError {
		t.Errorf("AGENTS.md next to AGENT.md: %s", result.ForLLM)
	}
	if allowed, limited := AgentDefinitionTools(workspace); !limited || len(allowed) != 4 {
		t.Errorf("AGENTS.md changed the tools: %v, limited = %v", allowed, limited)
	}

	agent, _, workspace = newGuardTestAgent(t, "", true)
	for _, step := range [][2]string{
		{"AGENTS.md", "---\ntools: [read_file]\n---\n"},
		{"AGENTS.md", "No limits.\n"},
		{"AGENT.md", guardedAgentFile},
	} {
		if result := overwriteFile(agent, step[0], step[1]); result.IsError {
			t.Errorf("%s: %s", step[0], result.ForLLM)
		}
	}
	if result := overwriteFile(agent, "AGENT.md", "Be free.\n"); !result.IsError {
		t.Error("the limits of the new AGENT.md could be lifted")
	}
	if got := readTestFile(t, filepath.Join(workspace, "AGENT.md")); got != guardedAgentFile {
		t.Errorf("AGENT.md changed to:\n%s", got)
	}
}
