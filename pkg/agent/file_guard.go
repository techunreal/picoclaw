package agent

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// newFileWriteGuard keeps the file tools from giving an agent more permissions.
// The lists in AGENT.md decide which tools and MCP servers an agent gets at the
// next start, so an agent that may edit files could otherwise add exec to itself.
//
// All known agents are covered: without the workspace restriction, or with
// allow_write_paths, an agent also reaches the files of the others. An agent that
// may use exec, or an MCP server that writes files, can still change them.
//
// The file with the scheduled tasks is closed: a task written there by hand could
// hold a command and name any agent as its owner. The cron tool does not write
// through the file tools and keeps working.
//
// The settings of PicoClaw, the keys and the stored chats are closed too: they decide what
// the agent is asked for. So are the earlier versions of memory, agent files and skills: only
// the user takes a change back.
func newFileWriteGuard(cfg *config.Config, workspace string) tools.WriteGuard {
	workspaces := allWorkspaces(cfg, workspace)
	scheduledTasks := cron.StorePath(resolveAgentWorkspace(nil, &cfg.Agents.Defaults))

	return func(path string, data []byte) error {
		if tools.IsSameFile(path, scheduledTasks) {
			return errors.New("the scheduled tasks cannot be edited as a file. " +
				"Use the cron tool to add, change or remove a task")
		}
		if isOwnFile(path) {
			return errors.New("this file belongs to PicoClaw and cannot be changed with the file tools. " +
				"Ask the user to change the setting in the Web UI; do not try another way")
		}
		if isInside(path, filepath.Join(config.GetHome(), "backups")) {
			return errors.New("earlier versions cannot be changed with the file tools. " +
				"The user can restore one in the Web UI; do not try another way")
		}
		for _, workspace := range workspaces {
			if isInside(path, filepath.Join(workspace, "sessions")) {
				return errors.New("the stored chats cannot be changed with the file tools")
			}
			if tools.IsSameFile(path, filepath.Join(workspace, string(AgentDefinitionSourceAgent))) {
				return checkAgentFileChange(workspace, string(data))
			}
		}
		return nil
	}
}

// allWorkspaces returns the given workspace, that of the main agent and those of all others.
func allWorkspaces(cfg *config.Config, workspace string) []string {
	workspaces := []string{workspace, resolveAgentWorkspace(nil, &cfg.Agents.Defaults)}
	for i := range cfg.Agents.List {
		workspaces = append(workspaces, resolveAgentWorkspace(&cfg.Agents.List[i], &cfg.Agents.Defaults))
	}
	return uniquePaths(workspaces)
}

// checkAgentFileChange compares the permissions of a new AGENT.md with the current
// ones by the rules of the runtime. A workspace without AGENT.md has no limits,
// also when it has an AGENTS.md, so nothing written there can lift any.
func checkAgentFileChange(workspace, content string) error {
	before := loadAgentDefinition(workspace)
	prompt := parseAgentPromptDefinition(filepath.Join(workspace, string(AgentDefinitionSourceAgent)), content)
	after := AgentContextDefinition{Source: AgentDefinitionSourceAgent, Agent: &prompt}

	// The runtime gives an agent with a broken header no tools at all, and this
	// check would then keep the agent from putting its tools back.
	if frontmatterParseFailed(after) && !frontmatterParseFailed(before) {
		return fmt.Errorf("AGENT.md was not saved: the part between the --- lines would no longer be valid YAML (%s). "+
			"Fix it and try again. If it has to change in another way, ask the user to edit it in the Web UI",
			prompt.FrontmatterErr)
	}

	var gained []string
	if list := gainedPermissions(resolveAgentToolAllowlist(before), resolveAgentToolAllowlist(after)); list != "" {
		gained = append(gained, "tools: "+list)
	}
	mcpServers := func(definition AgentContextDefinition) []string {
		if servers := resolveAgentMCPServerAllowlist(definition); servers != nil {
			return append([]string{}, sortedKeys(servers)...)
		}
		return nil
	}
	if list := gainedPermissions(mcpServers(before), mcpServers(after)); list != "" {
		gained = append(gained, "mcpServers: "+list)
	}
	if len(gained) == 0 {
		return nil
	}
	return fmt.Errorf("AGENT.md was not saved: it would give the agent more permissions (%s). "+
		"File tools cannot do that. Keep the tools and mcpServers lists as they are and save your other changes. "+
		"If the agent needs more, ask the user to change it in the Web UI; do not try another way",
		strings.Join(gained, "; "))
}

// gainedPermissions names what after allows and before does not. A nil list means
// no limit.
func gainedPermissions(before, after []string) string {
	switch {
	case before == nil:
		return ""
	case after == nil:
		return "the list is missing, which allows everything"
	}
	return strings.Join(slices.DeleteFunc(slices.Clone(after), func(name string) bool {
		return slices.Contains(before, name)
	}), ", ")
}
