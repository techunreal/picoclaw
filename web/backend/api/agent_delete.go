package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// agentRecords counts what an agent leaves outside its config entry.
type agentRecords struct {
	Chats int `json:"chats"`
	Tasks int `json:"tasks"`
}

// workspaceIsShared reports whether another agent works in the same folder, or in a
// folder below it.
func workspaceIsShared(cfg *config.Config, agentID, workspace string) bool {
	others := []string{expandHomePath(cfg.Agents.Defaults.Workspace)}
	for _, other := range cfg.Agents.List {
		if routing.NormalizeAgentID(other.ID) != agentID {
			path, _ := effectiveAgentWorkspace(cfg, other)
			others = append(others, path)
		}
	}
	for _, other := range others {
		if strings.EqualFold(filepath.Clean(other), filepath.Clean(workspace)) || pathInsideDir(workspace, other) {
			return true
		}
	}
	return false
}

// sessionsOfAgent returns the chats and task runs that belong to an agent. In a folder
// that several agents share, the saved owner decides.
func sessionsOfAgent(cfg *config.Config, agentID string, stored []sessionpurge.Session) []sessionpurge.Session {
	ownDir := ""
	if agentCfg, ok := findAgentConfig(cfg, agentID); ok {
		workspace, _ := effectiveAgentWorkspace(cfg, *agentCfg)
		if !workspaceIsShared(cfg, agentID, workspace) {
			ownDir = filepath.Clean(resolveSessionsDir(workspace))
		}
	}
	var own []sessionpurge.Session
	for _, s := range stored {
		if s.Dir == ownDir || s.AgentID() == agentID {
			own = append(own, s)
		}
	}
	return own
}

func sessionsOfJobs(jobIDs []string, stored []sessionpurge.Session) []sessionpurge.Session {
	var runs []sessionpurge.Session
	for _, s := range stored {
		for _, jobID := range jobIDs {
			if s.HasKeyPrefix(session.CronRunPrefix(jobID)) {
				runs = append(runs, s)
				break
			}
		}
	}
	return runs
}

// deleteAgentRecords removes the chats and scheduled tasks of an agent.
func (h *Handler) deleteAgentRecords(ctx context.Context, cfg *config.Config, agentID string) (agentRecords, error) {
	var records agentRecords
	var answer struct {
		JobIDs []string `json:"job_ids"`
	}
	asked, err := h.forgetInGateway(ctx, "/sessions/forget-agent", map[string]any{"agent_id": agentID}, &answer)
	if err != nil {
		return records, err
	}
	if !asked {
		service, err := loadCronService(cfg)
		if err != nil {
			return records, err
		}
		if answer.JobIDs, err = service.RemoveJobsOfAgent(agentID); err != nil {
			return records, err
		}
	}
	records.Tasks = len(answer.JobIDs)

	dirs := allSessionDirs(cfg)
	stored := sessionpurge.List(dirs).Sessions
	doomed := append(sessionsOfAgent(cfg, agentID, stored), sessionsOfJobs(answer.JobIDs, stored)...)
	result, err := sessionpurge.Delete(ctx, dirs, doomed)
	records.Chats = result.Chats
	return records, err
}

// loadCronService reads the task file without starting the scheduler.
func loadCronService(cfg *config.Config) (*cron.CronService, error) {
	service := cron.NewCronService(cron.StorePath(cfg.WorkspacePath()), nil)
	return service, service.Load()
}

// handleAgentDeletionPreview tells the delete dialog what will go with the agent.
//
//	GET /api/agents/{id}/deletion
func (h *Handler) handleAgentDeletionPreview(w http.ResponseWriter, r *http.Request) {
	id := routing.NormalizeAgentID(strings.TrimSpace(r.PathValue("id")))
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAgentsAPIError(w, http.StatusInternalServerError, "config_load_failed", err.Error())
		return
	}
	if _, ok := findAgentConfig(cfg, id); !ok {
		writeAgentsAPIError(w, http.StatusNotFound, "agent_not_found", "Agent not found.")
		return
	}
	service, err := loadCronService(cfg)
	if err != nil {
		writeAgentsAPIError(w, http.StatusInternalServerError, "tasks_unreadable", err.Error())
		return
	}
	records := agentRecords{
		Chats: len(sessionsOfAgent(cfg, id, sessionpurge.List(allSessionDirs(cfg)).Sessions)),
	}
	for _, job := range service.ListJobs(true) {
		if job.OwnedBy(id) {
			records.Tasks++
		}
	}
	writeJSON(w, http.StatusOK, records)
}
