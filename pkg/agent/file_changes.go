package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/tools"
)

var errIncognitoMemory = errors.New("not saved: this is an incognito chat, so nothing can be saved to memory or " +
	"daily notes. Tell the user; do not try another way or another file")

// fileLayout tells where the files of all agents are. Without a config there is only the
// given workspace.
func fileLayout(cfg *config.Config, workspace string) agentfiles.Layout {
	layout := agentfiles.Layout{Home: config.GetHome(), Main: workspace}
	if cfg == nil {
		return layout
	}
	layout.Main = resolveAgentWorkspace(nil, &cfg.Agents.Defaults)
	for i := range cfg.Agents.List {
		agent := &cfg.Agents.List[i]
		layout.Agents = append(layout.Agents, agentfiles.Agent{
			ID: routing.NormalizeAgentID(agent.ID), Workspace: resolveAgentWorkspace(agent, &cfg.Agents.Defaults),
		})
	}
	return layout
}

// newChangeKeeper returns what the file tools of an agent call for every change. It keeps
// the memory out of incognito chats, and makes changes of memory, agent files and skills
// undoable.
func newChangeKeeper(cfg *config.Config, workspace string) tools.ChangeKeeper {
	workspaces := allWorkspaces(cfg, workspace)
	layout := fileLayout(cfg, workspace)
	alone := agentfiles.NewTracker() // for calls without a turn
	return func(ctx context.Context, path string, change func() error) error {
		if tools.ToolIncognito(ctx) && isMemoryPath(workspaces, path) {
			return errIncognitoMemory
		}
		al, ts := AgentLoopFromContext(ctx), turnStateFromContext(ctx)
		if al == nil || ts == nil {
			_, err := alone.Change(ctx, layout, path, agentfiles.Chat{}, agentfiles.Answer{}, change)
			return err
		}
		root := ts.root()
		shown, err := al.fileChanges.Change(ctx, layout, path, al.fileChangesOf(root), root.answer(), change)
		if shown {
			al.fileChanged(root)
		}
		return err
	}
}

// isMemoryPath reports whether path is in the memory folder of one of the workspaces, also
// when it leads there through a link.
func isMemoryPath(workspaces []string, path string) bool {
	paths := []string{path}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		paths = append(paths, resolved)
	}
	for _, workspace := range workspaces {
		folder := filepath.Join(workspace, "memory")
		for _, path := range paths {
			if isInside(path, folder) || tools.IsSameFile(path, filepath.Join(folder, "MEMORY.md")) {
				return true
			}
		}
	}
	return false
}

// fileChangesOf says where the changes of a chat are remembered: next to the chat, or only
// in memory for an incognito one. root is the turn of the chat, not of a sub-agent.
func (al *AgentLoop) fileChangesOf(root *turnState) agentfiles.Chat {
	switch {
	case root.sessionKey == "" || root.opts.NoHistory || al.isTurnForgotten(root):
		return agentfiles.Chat{}
	case root.isIncognito():
		return agentfiles.Chat{Incognito: root.sessionKey}
	}
	return agentfiles.Chat{Path: agentfiles.ChangesPath(
		filepath.Join(root.agent.Workspace, "sessions"), memory.SanitizeKey(root.sessionKey))}
}

// answer names the answer of a turn. Turn IDs alone start again with the gateway.
func (ts *turnState) answer() agentfiles.Answer {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return agentfiles.Answer{
		ID: fmt.Sprintf("%s-%d", ts.turnID, ts.startedAt.UnixNano()), StartedAt: ts.startedAt, EndedAt: ts.endedAt,
	}
}

// fileChanged remembers that the answer has something to show. A sub-agent in the background
// can change a file after the answer has ended.
func (al *AgentLoop) fileChanged(root *turnState) {
	root.mu.Lock()
	root.filesChanged = true
	ended := !root.endedAt.IsZero()
	root.mu.Unlock()
	if ended {
		al.publishFileChanges(root)
	}
}

func (al *AgentLoop) endFileChanges(ts *turnState) {
	if ts.parentTurnState != nil {
		return
	}
	ts.mu.Lock()
	ts.endedAt = time.Now()
	changed := ts.filesChanged || len(ts.replacedFiles) > 0
	ts.mu.Unlock()
	if changed {
		al.publishFileChanges(ts)
	}
}

// publishFileChanges stores when the answer ended and shows its changes in the open pages.
func (al *AgentLoop) publishFileChanges(root *turnState) {
	answer := root.answer()
	changes, err := al.fileChanges.End(
		context.Background(), fileLayout(al.GetConfig(), root.workspace), al.fileChangesOf(root), answer)
	if err != nil {
		logger.WarnCF("agent", "Could not finish the list of changed files", map[string]any{"error": err.Error()})
		return
	}
	update := agentfiles.Update{
		QuestionID: root.opts.Dispatch.MessageID(), AnsweredAt: answer.EndedAt.UnixMilli(), Changes: []agentfiles.View{},
	}
	for _, change := range changes {
		update.Changes = append(update.Changes, change.View())
	}
	for _, id := range root.replacedFiles {
		if !slices.ContainsFunc(update.Changes, func(v agentfiles.View) bool { return v.ID == id }) {
			update.Gone = append(update.Gone, id)
		}
	}
	al.withFileChanges(root.channel, func(target channels.FileChangesCapable) {
		target.FileChangesUpdated(root.chatID, update)
	})
}

func (al *AgentLoop) withFileChanges(channel string, call func(target channels.FileChangesCapable)) {
	if al.channelManager == nil {
		return
	}
	if target, ok := al.channelManager.GetChannel(channel); ok {
		if capable, ok := target.(channels.FileChangesCapable); ok {
			call(capable)
		}
	}
}

// takeOverFileChanges is called when the user replaces the last answer. The files stay as
// that answer left them, so its changes move to the new one.
func (al *AgentLoop) takeOverFileChanges(ctx context.Context, ts *turnState) {
	if ts.rewoundTo == nil {
		return
	}
	changes, err := al.fileChanges.Replace(
		ctx, fileLayout(al.GetConfig(), ts.workspace), al.fileChangesOf(ts), *ts.rewoundTo, ts.answer())
	if err != nil {
		logger.WarnCF("agent", "Could not keep the changes of a replaced answer", map[string]any{"error": err.Error()})
	}
	for _, change := range changes {
		ts.replacedFiles = append(ts.replacedFiles, change.ID)
	}
}

// undoneFiles returns the files whose change the user took back while the chat still says
// that it was saved. A later change of the same file ends that, and so does replacing the
// answer.
func (al *AgentLoop) undoneFiles(ts *turnState) []string {
	if ts.parentTurnState != nil {
		return nil
	}
	changes, err := al.fileChanges.Changes(al.fileChangesOf(ts))
	if err != nil {
		return nil
	}
	var undone []string
	for _, change := range changes {
		name := change.Path
		if change.Owner != "" && change.Owner != ts.agentID {
			name += " of the agent " + change.Owner
		}
		undone = slices.DeleteFunc(undone, func(known string) bool { return known == name })
		if change.UndoneAt != nil && !change.Replaced {
			undone = append(undone, name)
		}
	}
	return undone
}

// UndoFileChange takes back a change of a chat of the Web UI. sessionKeys are the stored
// sessions of the chat; an incognito chat has none.
func (al *AgentLoop) UndoFileChange(
	ctx context.Context, chatID string, sessionKeys []string, id string,
) (agentfiles.View, error) {
	cfg := al.GetConfig()
	var chats []agentfiles.Chat
	if open, ok := al.incognitoChats.Load("pico " + chatID); ok {
		for _, key := range open.(*incognitoChat).sessionKeys() {
			chats = append(chats, agentfiles.Chat{Incognito: key})
		}
	}
	for _, key := range sessionKeys {
		if key = strings.TrimSpace(key); key == "" || al.isSessionForgotten(key) {
			continue
		}
		for _, dir := range SessionDirs(cfg) {
			chats = append(chats, agentfiles.Chat{Path: agentfiles.ChangesPath(dir, memory.SanitizeKey(key))})
		}
	}
	for _, chat := range chats {
		change, err := al.fileChanges.Undo(ctx, fileLayout(cfg, cfg.WorkspacePath()), chat, id)
		if errors.Is(err, agentfiles.ErrNoChange) && change.ID == "" {
			continue
		}
		if err == nil {
			al.withFileChanges("pico", func(target channels.FileChangesCapable) {
				target.FileChangesUpdated(chatID, agentfiles.Update{Changes: []agentfiles.View{change.View()}})
			})
		}
		return change.View(), err
	}
	return agentfiles.View{}, agentfiles.ErrNoChange
}
