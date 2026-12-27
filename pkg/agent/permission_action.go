package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/tools"
	fstools "github.com/sipeed/picoclaw/pkg/tools/fs"
)

// action is what a tool call would do, as far as permission is concerned.
type action struct {
	level  permission.Level
	kind   permission.Kind
	name   string // see permission.Question.Action
	fields []permission.Field
	// command and folder are set for a command that can be allowed for good.
	command string
	folder  string
	// readOnly is the safe form of a command from the list.
	readOnly *permission.ReadOnlyCommand
}

func (a *action) add(name, value string) {
	if strings.TrimSpace(value) != "" {
		a.fields = append(a.fields, permission.Field{Name: name, Value: value})
	}
}

func textArg(args map[string]any, name string) string {
	switch value := args[name].(type) {
	case nil:
		return ""
	case string:
		return value
	default:
		return fmt.Sprint(value)
	}
}

// actionOf classifies a call. A tool that is not known here counts as one that changes
// something, so that a new tool cannot be forgotten. ctx is the context of the call.
func (ts *turnState) actionOf(ctx context.Context, name string, args map[string]any) action {
	tool, _ := ts.agent.Tools.Get(name)
	// First, because looking at such a path already connects to the other computer.
	if a, ok := networkFileAction(tool, name, args); ok && name != "message" {
		return a
	}
	switch tool := tool.(type) {
	case *tools.ExecTool:
		return execAction(ctx, tool, args)
	case *tools.CronTool:
		return cronAction(tool, args)
	case *tools.MCPTool:
		if tool.ReadOnly() {
			return action{}
		}
		a := action{level: permission.Change, kind: permission.Tools, name: "mcp_tool"}
		server, original := tool.Origin()
		a.add("server", server)
		a.add("tool", original)
		a.add("arguments", formatArguments(args))
		return a
	case interface{ Target(map[string]any) string }:
		return fileAction(tool.Target(args), args)
	}

	switch name {
	case "read_file", "list_dir", "load_image", "web_search", "web_fetch", "browser", "find_skills",
		"tool_search_tool_regex", "tool_search_tool_bm25", "spawn_status",
		// The agent's own chats.
		"short_grep", "short_expand",
		// What a sub-agent does is checked there.
		"subagent", "spawn", "delegate",
		// These can only send to the same chat.
		"send_file", "send_tts":
		return action{}
	case "message", "reaction":
		return ts.messageAction(name, args)
	case "install_skill":
		a := action{level: permission.Change, kind: permission.Tasks, name: "skill"}
		a.add("skill", textArg(args, "slug"))
		a.add("version", textArg(args, "version"))
		a.add("registry", textArg(args, "registry"))
		return a
	case "i2c", "spi", "serial":
		switch textArg(args, "action") {
		case "detect", "scan", "read", "list":
			return action{}
		}
		a := action{level: permission.Change, kind: permission.Tools, name: "hardware"}
		a.add("tool", name)
		a.add("arguments", formatArguments(args))
		return a
	}
	a := action{level: permission.Change, kind: permission.Tools, name: "other_tool"}
	a.add("tool", name)
	a.add("arguments", formatArguments(args))
	return a
}

func formatArguments(args map[string]any) string {
	data, err := json.MarshalIndent(args, "", "  ")
	if err != nil {
		return fmt.Sprint(args)
	}
	return string(data)
}

func execAction(ctx context.Context, tool *tools.ExecTool, args map[string]any) action {
	switch textArg(args, "action") {
	case "run":
		folder, refused := tool.CommandFolder(ctx, args)
		if refused != nil {
			return action{} // exec refuses it without running anything
		}
		if absolute, err := filepath.Abs(folder); err == nil {
			folder = absolute
		}
		command := textArg(args, "command")
		a := action{
			level: permission.Change, kind: permission.Commands, name: "command", command: command, folder: folder,
		}
		a.add("command", command)
		a.add("folder", folder)
		if safe, ok := permission.ReadOnly(command, folder); ok {
			a.level, a.readOnly = permission.Careful, &safe
		}
		return a
	case "write", "send-keys":
		a := action{level: permission.Change, kind: permission.Commands, name: "command_input"}
		a.add("input", textArg(args, "data")+textArg(args, "keys"))
		a.add("running_command", tool.SessionCommand(textArg(args, "sessionId")))
		return a
	}
	return action{}
}

func cronAction(tool *tools.CronTool, args map[string]any) action {
	what := textArg(args, "action")
	if what == "list" || what == "get" {
		return action{}
	}
	a := action{level: permission.Change, kind: permission.Tasks, name: "task_" + what}
	if name, text, command, ok := tool.DescribeJob(textArg(args, "job_id")); ok {
		a.add("existing_task", name)
		a.add("existing_message", text)
		a.add("existing_command", command)
	}
	a.add("name", textArg(args, "name"))
	a.add("task", textArg(args, "message"))
	a.add("command", textArg(args, "command"))
	a.add("at_seconds", textArg(args, "at_seconds"))
	a.add("every_seconds", textArg(args, "every_seconds"))
	a.add("cron_expr", textArg(args, "cron_expr"))
	return a
}

// networkFileAction is the action of a file tool that would open a path on another
// computer. Windows sends the user's name and a proof of the password there.
func networkFileAction(tool tools.Tool, name string, args map[string]any) (action, bool) {
	if tool, ok := tool.(interface{ OpensAnyPath() bool }); !ok || !tool.OpensAnyPath() {
		return action{}, false
	}
	paths := append(attachedFiles(args), textArg(args, "path"))
	paths = slices.DeleteFunc(paths, func(path string) bool {
		return !permission.IsNetworkPath(strings.TrimSpace(path))
	})
	if len(paths) == 0 {
		return action{}, false
	}
	a := action{level: permission.Change, kind: permission.Files, name: "network_file"}
	if _, writes := tool.(interface{ Target(map[string]any) string }); writes {
		a.kind = permission.ProgramFiles // it cannot be checked what the file is
	}
	a.add("tool", name)
	a.add("file", strings.Join(paths, "\n"))
	a.add("old_text", textArg(args, "old_text"))
	a.add("new_text", textArg(args, "new_text"))
	a.add("content", textArg(args, "content"))
	return a, true
}

func attachedFiles(args map[string]any) []string {
	files, _ := args["media"].([]any)
	var paths []string
	for _, file := range files {
		if file, ok := file.(map[string]any); ok {
			paths = append(paths, textArg(file, "path"))
		}
	}
	return paths
}

func (ts *turnState) messageAction(name string, args map[string]any) action {
	channel, chatID := textArg(args, "channel"), textArg(args, "chat_id")
	if channel == "" {
		channel = ts.channel
	}
	if chatID == "" {
		chatID = ts.chatID
	}
	if channel == ts.channel && chatID == ts.chatID {
		tool, _ := ts.agent.Tools.Get(name)
		a, _ := networkFileAction(tool, name, args)
		return a
	}
	a := action{level: permission.Change, kind: permission.Messages, name: name}
	a.add("to", channel+": "+chatID)
	a.add("text", textArg(args, "content"))
	a.add("files", strings.Join(attachedFiles(args), "\n"))
	return a
}

func fileAction(path string, args map[string]any) action {
	a := action{level: permission.Careful, kind: permission.Files, name: "file"}
	real, err := fstools.ResolveLinks(path)
	if err != nil {
		real = path
	}
	switch {
	case strings.EqualFold(tidyName(filepath.Base(path)), "HEARTBEAT.md"),
		strings.EqualFold(tidyName(filepath.Base(real)), "HEARTBEAT.md"):
		a.level, a.kind, a.name = permission.Change, permission.Tasks, "heartbeat_file"
	case isProgramFile(path), isProgramFile(real):
		a.level, a.kind, a.name = permission.Change, permission.ProgramFiles, "program_file"
	}
	a.add("file", real)
	a.add("old_text", textArg(args, "old_text"))
	a.add("new_text", textArg(args, "new_text"))
	a.add("content", textArg(args, "content"))
	return a
}

// tidyName is the name that Windows uses for a file.
func tidyName(name string) string {
	name, _, _ = strings.Cut(name, ":") // alternate data stream
	return strings.TrimRight(name, " .")
}

// isProgramFile reports whether another program runs the file later by itself, or reads
// from it what to run: git, the start of Windows and PowerShell.
func isProgramFile(path string) bool {
	var names []string
	for current := filepath.Clean(path); ; {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		name := strings.ToLower(tidyName(filepath.Base(current)))
		// A short name such as GIT~1.
		if strings.Contains(name, "~") && isSameExistingFile(current, filepath.Join(parent, ".git")) {
			name = ".git"
		}
		names = append([]string{name}, names...)
		current = parent
	}
	for i, name := range names {
		next := func(n int) string {
			if i+n < len(names) {
				return names[i+n]
			}
			return ""
		}
		switch name {
		case ".git":
			return true
		case "start menu":
			if next(1) == "programs" && next(2) == "startup" {
				return true
			}
		case "windowspowershell", "powershell":
			if next(1) == "modules" || strings.HasSuffix(next(1), "profile.ps1") {
				return true
			}
		}
	}
	return false
}

func isSameExistingFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// ownFiles are files in PicoClaw's folder that decide what is allowed, or with which
// someone could answer for the user. File tools cannot change them.
var ownFiles = []string{
	permission.FileName, "config.json", ".security.yml", ".picoclaw.pid",
	"launcher-config.json", "launcher-auth.db", "launcher-sessions.json", "launcher-session.key",
}

func isOwnFile(path string) bool {
	for _, name := range ownFiles {
		if tools.IsSameFile(path, filepath.Join(config.GetHome(), name)) {
			return true
		}
	}
	configPath := os.Getenv(config.EnvConfig)
	return configPath != "" && tools.IsSameFile(path, configPath)
}

// isInside reports whether path is in the folder, also through a link or a short name.
func isInside(path, folder string) bool {
	for current := path; ; {
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		if tools.IsSameFile(parent, folder) {
			return true
		}
		current = parent
	}
}
