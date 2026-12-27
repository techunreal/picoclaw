package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func agentFileHistory(t *testing.T, mux *http.ServeMux, id string) []agentFileHistoryEntry {
	t.Helper()
	rec := doAgentFileRequest(t, mux, http.MethodGet, "/api/agent/files/"+id+"/history", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("history status = %d body=%s", rec.Code, rec.Body.String())
	}
	return decodeAgentFileResponse[agentFileHistoryResponse](t, rec).History
}

func TestSavingWaitsForTheGateway(t *testing.T) {
	configPath, workspace := setupAgentFilesTestEnv(t)
	path := filepath.Join(workspace, "memory", "MEMORY.md")
	writeAgentFileFixture(t, path, "old")
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	mux := newAgentFilesTestMux(t, configPath)

	unlock, err := agentFileLayout(cfg).Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	status := make(chan int, 1)
	go func() {
		status <- doAgentFileRequest(t, mux, http.MethodPut, "/api/agent/files/memory",
			agentFileWriteRequest{Content: "mine", Revision: agentFileRevision([]byte("old"))}).Code
	}()
	// The agent changes the file while the page waits, so the page must not overwrite it.
	writeAgentFileFixture(t, path, "of the agent")
	unlock()
	if got := <-status; got != http.StatusConflict {
		t.Errorf("status = %d, want a conflict", got)
	}
	if data, _ := os.ReadFile(path); string(data) != "of the agent" {
		t.Errorf("content = %q", data)
	}
}

func TestFilesThatAreGoneCanBeRestored(t *testing.T) {
	configPath, workspace := setupAgentFilesTestEnv(t)
	mux := newAgentFilesTestMux(t, configPath)
	for _, id := range []string{"daily:20260102", "skill:workspace:demo"} {
		cfg, _ := config.LoadConfig(configPath)
		file, err := agentFileLayout(cfg).File("", id)
		if err != nil {
			t.Fatal(err)
		}
		writeAgentFileFixture(t, file.Path, "one")
		rec := doAgentFileRequest(t, mux, http.MethodPut, "/api/agent/files/"+id,
			agentFileWriteRequest{Content: "two", Revision: agentFileRevision([]byte("one"))})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %s", id, rec.Body.String())
		}
		if err := os.RemoveAll(filepath.Dir(file.Path)); err != nil {
			t.Fatal(err)
		}

		listed := false
		groups := decodeAgentFileResponse[agentFileListResponse](t,
			doAgentFileRequest(t, mux, http.MethodGet, "/api/agent/files", nil)).Groups
		for _, group := range groups {
			for _, item := range group.Files {
				listed = listed || (item.ID == id && !item.Exists)
			}
		}
		if !listed {
			t.Errorf("%s is not listed", id)
		}
		if rec := doAgentFileRequest(t, mux, http.MethodGet, "/api/agent/files/"+id, nil); rec.Code != http.StatusOK {
			t.Errorf("%s: opening it = %d", id, rec.Code)
		}
		history := agentFileHistory(t, mux, id)
		if len(history) != 1 {
			t.Fatalf("%s: history = %+v", id, history)
		}
		rec = doAgentFileRequest(t, mux, http.MethodPost, "/api/agent/files/"+id+"/restore",
			agentFileRestoreRequest{Revision: history[0].Revision})
		if data, _ := os.ReadFile(file.Path); rec.Code != http.StatusOK || string(data) != "one" {
			t.Errorf("%s: restore = %d, content %q", id, rec.Code, data)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "AGENT.md")); err == nil {
		t.Error("restoring made another file")
	}
}
