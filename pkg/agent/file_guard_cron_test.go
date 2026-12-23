package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

// The scheduler reads its tasks from this file at the start. Writing it by hand
// would get around the checks of the cron tool, owner included.
func TestFileTools_CannotWriteScheduledTasks(t *testing.T) {
	for _, restrict := range []bool{true, false} {
		for _, exists := range []bool{true, false} {
			root := t.TempDir()
			workspace := filepath.Join(root, "workspace")
			jobs := filepath.Join(workspace, "cron", "jobs.json")
			writeTestFile(t, filepath.Join(workspace, "AGENT.md"), "Main.\n")
			names := []string{"cron/jobs.json", "./cron/../cron/jobs.json"}
			if exists {
				writeTestFile(t, jobs, `{"jobs":[]}`)
				linkFolder(t, filepath.Join(workspace, "cron"), filepath.Join(workspace, "tasks"))
				names = append(names, "tasks/jobs.json")
			}
			if runtime.GOOS == "windows" {
				names = append(names, `cron\jobs.json`, "Cron/JOBS.json", "cron/jobs.json.", "cron /jobs.json", "cron/jobs.json::$DATA")
			}
			cfg := config.DefaultConfig()
			cfg.Agents.Defaults.Workspace = workspace
			cfg.Agents.Defaults.RestrictToWorkspace = restrict
			cfg.Agents.Defaults.ModelName = "test-model"
			agent := NewAgentInstance(nil, &cfg.Agents.Defaults, cfg, &mockProvider{})
			t.Cleanup(func() { _ = agent.Close() })

			for _, name := range names {
				path := name
				if !restrict {
					path = workspace + string(filepath.Separator) + name
				}
				for tool, args := range map[string]map[string]any{
					"write_file":  {"path": path, "content": `{"jobs":[1]}`, "overwrite": true},
					"append_file": {"path": path, "content": " "},
					"edit_file":   {"path": path, "old_text": "[]", "new_text": "[1]"},
				} {
					result := agent.Tools.Execute(context.Background(), tool, args)
					if !result.IsError {
						t.Errorf("restrict=%v exists=%v: %s on %q was allowed", restrict, exists, tool, name)
					} else if tool == "write_file" && name == "cron/jobs.json" && !strings.Contains(result.ForLLM, "cron tool") {
						t.Errorf("the message does not name the cron tool: %s", result.ForLLM)
					}
				}
			}
			if data, err := os.ReadFile(jobs); exists && string(data) != `{"jobs":[]}` || !exists && err == nil {
				t.Errorf("restrict=%v exists=%v: jobs.json is now %q", restrict, exists, data)
			}

			// Only this file is closed.
			for _, name := range []string{"cron/notes.md", "jobs.json", "project/cron/jobs.json"} {
				path := filepath.Join(workspace, name)
				if result := overwriteFile(agent, path, "x"); result.IsError {
					t.Errorf("%s: %s", name, result.ForLLM)
				}
			}
			if exists {
				result := agent.Tools.Execute(context.Background(), "read_file", map[string]any{"path": "cron/jobs.json"})
				if restrict && result.IsError {
					t.Errorf("reading: %s", result.ForLLM)
				}
			}
		}
	}
}

func TestCronTool_StillSavesTasksOfMain(t *testing.T) {
	b := newCronTestBench(t)
	job := b.add("main", "drink water", "")
	path := filepath.Join(b.root, "workspace", "cron", "jobs.json")
	if saved := readTestFile(t, path); !strings.Contains(saved, job.ID) {
		t.Errorf("jobs.json: %s", saved)
	}
	main, _ := b.loop.GetRegistry().GetAgent("main")
	if result := overwriteFile(main, "cron/jobs.json", "{}"); !result.IsError {
		t.Error("write_file replaced the tasks")
	}
	wantAllowed(t, "update", b.call("main", map[string]any{
		"action": "update", "job_id": job.ID, "message": "drink tea",
	}))
	wantAllowed(t, "remove", b.call("main", map[string]any{"action": "remove", "job_id": job.ID}))
	if saved := readTestFile(t, path); strings.Contains(saved, job.ID) {
		t.Errorf("the task is still saved: %s", saved)
	}
}
