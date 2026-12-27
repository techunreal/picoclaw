package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/session"
)

func (e *deletionEnv) tasks() *cron.CronService {
	return cron.NewCronService(cron.StorePath(filepath.Join(e.home, "workspace")), nil)
}

func (e *deletionEnv) addTask(agentID, text string) string {
	e.t.Helper()
	every := int64(3_600_000)
	job, err := e.tasks().AddJobWithPayload(text, cron.CronSchedule{Kind: "every", EveryMS: &every}, cron.CronPayload{
		Message: text, Channel: "pico", To: "pico:x", AgentID: agentID,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return job.ID
}

// addRun stores one run of a task, the way the gateway does.
func (e *deletionEnv) addRun(agentID, jobID, run, text string) {
	e.addSession(agentID, session.CronRunPrefix(jobID)+run, &session.SessionScope{
		Version: session.ScopeVersionV1, AgentID: agentID, Channel: "pico",
	}, text)
}

func (e *deletionEnv) agentIDs() string {
	cfg, err := config.LoadConfig(e.configPath)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []string
	for _, agent := range cfg.Agents.List {
		ids = append(ids, agent.ID)
	}
	return strings.Join(ids, ",")
}

func TestDeleteAgentRemovesItsChatsAndTasks(t *testing.T) {
	e := newDeletionEnv(t)
	e.addChat("main", "kept", "ordinary words")
	e.addChat("research", "gone", deletedWord+" chat")
	jobID := e.addTask("research", deletedWord+" task")
	e.addRun("research", jobID, "1", deletedWord+" run")
	mainJob := e.addTask("main", "ordinary task")
	e.addRun("main", mainJob, "1", "ordinary run")
	e.addTask("", "task without owner")

	rec := e.request(http.MethodGet, "/api/agents/research/deletion", "")
	var preview agentRecords
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || preview != (agentRecords{Chats: 2, Tasks: 1}) {
		t.Errorf("preview = %d %s, want 2 chats and 1 task", rec.Code, rec.Body)
	}
	if rec := e.request(http.MethodDelete, "/api/agents/research", ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if found := e.filesWith(deletedWord); len(found) > 0 {
		t.Errorf("deleted text is still in %v", found)
	}
	for text, want := range map[string]int{"ordinary words": 2, "ordinary task": 1, "ordinary run": 2, "task without owner": 1} {
		if found := e.filesWith(text); len(found) != want {
			t.Errorf("%q is in %v, want %d files", text, found, want)
		}
	}

	// An agent that is created again with the same ID starts without tasks.
	cfg, err := config.LoadConfig(e.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agents.List = append(cfg.Agents.List, config.AgentConfig{ID: "research"})
	if err := config.SaveConfig(e.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	for _, job := range e.tasks().ListJobs(true) {
		if job.OwnedBy("research") {
			t.Errorf("the new agent inherited the task %+v", job)
		}
	}
}

func TestDeleteAgentInASharedWorkspaceKeepsTheOthers(t *testing.T) {
	e := newDeletionEnv(t)
	cfg, err := config.LoadConfig(e.configPath)
	if err != nil {
		t.Fatal(err)
	}
	agents := filepath.Join(e.home, "agents")
	cfg.Agents.List = append(cfg.Agents.List,
		config.AgentConfig{ID: "guest", Workspace: filepath.Join(e.home, "workspace")},
		config.AgentConfig{ID: "twin", Workspace: filepath.Join(agents, "research")},
		config.AgentConfig{ID: "parent", Workspace: filepath.Join(agents, "group")},
		config.AgentConfig{ID: "child", Workspace: filepath.Join(agents, "group", "child")},
	)
	if err := config.SaveConfig(e.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(agents, "group", "child", "notes.md")
	writeTestFile(t, child, "notes of the child")
	e.addChat("main", "kept", "ordinary words")
	e.addChat("research", "other", "ordinary words")
	for agentID, folder := range map[string]string{"guest": "main", "twin": "research"} {
		key := chatKey(agentID, "gone")
		e.addSession(folder, key, &session.SessionScope{
			Version: session.ScopeVersionV1, AgentID: agentID, Channel: "pico",
			Values: map[string]string{"chat": "direct:pico:gone"},
		}, deletedWord)
	}

	for _, agentID := range []string{"guest", "twin", "parent"} {
		rec := e.request(http.MethodDelete, "/api/agents/"+agentID, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "left on disk") {
			t.Errorf("%s: %d %s", agentID, rec.Code, rec.Body)
		}
	}
	if found := e.filesWith(deletedWord); len(found) > 0 {
		t.Errorf("deleted text is still in %v", found)
	}
	if found := e.filesWith("ordinary words"); len(found) != 3 {
		t.Errorf("the other chats are in %v, want 3 files", found)
	}
	if _, err := os.Stat(child); err != nil {
		t.Errorf("the files of another agent are gone: %v", err)
	}
}

func TestDeleteAgentWithARunningGateway(t *testing.T) {
	e := newDeletionEnv(t)
	e.addChat("research", "gone", deletedWord)
	jobID := e.addTask("main", "a task that the gateway removes")
	e.addRun("main", jobID, "1", deletedWord+" run")
	busy := true
	e.fakeGateway(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sessions/forget-agent" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if busy {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "still_running", "error": "still busy"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"job_ids": []string{jobID}})
	})
	before := len(e.filesWith(deletedWord))
	if rec := e.request(http.MethodDelete, "/api/agents/research", ""); rec.Code != http.StatusConflict {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
	if got := len(e.filesWith(deletedWord)); got != before || !strings.Contains(e.agentIDs(), "research") {
		t.Errorf("something was deleted after a refusal: %d of %d files, agents %s", got, before, e.agentIDs())
	}
	busy = false
	if rec := e.request(http.MethodDelete, "/api/agents/research", ""); rec.Code != http.StatusOK {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
	if found := e.filesWith(deletedWord); len(found) > 0 {
		t.Errorf("deleted text is still in %v", found)
	}
	// The running service owns the task file.
	if len(e.tasks().ListJobs(true)) != 1 {
		t.Error("the launcher changed the task file of a running gateway")
	}
}

func TestDeleteAgentRemovesItsEarlierVersions(t *testing.T) {
	e := newDeletionEnv(t)
	put := func(parts ...string) string {
		path := filepath.Join(append([]string{e.home, "backups"}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	gone := []string{
		put("agent-files", "research", "memory", "1.md"),
		put("agent-files", "research", "skill-workspace-x", "1.md"),
		put("agent-imports", "research", "20261124-101010", "AGENT.md"),
	}
	kept := []string{
		put("agent-files", "memory", "1.md"),
		put("agent-files", "deleted-long-ago", "memory", "1.md"),
		put("agent-files", "research-2", "memory", "1.md"),
		put("agent-imports", "deleted-long-ago", "20261124-101010", "AGENT.md"),
		put("skills", "workspace-x", "1.md"),
	}
	check := func(paths []string, want bool) {
		t.Helper()
		for _, path := range paths {
			if _, err := os.Stat(path); (err == nil) != want {
				t.Errorf("%s exists = %v, want %v", path, err == nil, want)
			}
		}
	}
	if rec := e.request(http.MethodDelete, "/api/agents/research", ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	check(gone, false)
	check(kept, true)
	if _, err := os.Stat(filepath.Join(e.home, "backups", "agent-files", "research")); err == nil {
		t.Error("the empty folder is still there")
	}
}

// The main agent has the versions of its memory in a folder called "memory".
func TestDeleteAgentWithTheNameOfAFile(t *testing.T) {
	e := newDeletionEnv(t)
	cfg, err := config.LoadConfig(e.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agents.List = append(cfg.Agents.List, config.AgentConfig{ID: "memory"})
	if err := config.SaveConfig(e.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	versions := filepath.Join(e.home, "backups", "agent-files", "memory")
	for _, path := range []string{"1.md", filepath.Join("soul", "1.md")} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(versions, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(versions, path), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if rec := e.request(http.MethodDelete, "/api/agents/memory", ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(versions, "1.md")); err != nil {
		t.Error("a version of the main agent is gone")
	}
	if _, err := os.Stat(filepath.Join(versions, "soul")); err == nil {
		t.Error("the versions of the agent are still there")
	}
}
