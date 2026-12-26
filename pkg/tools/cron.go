package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/utils"
)

// JobExecutor is the interface for executing cron jobs through the agent
type JobExecutor interface {
	// ProcessAsAgent runs content as a turn of the given agent. Without an ID the
	// routing rules choose the agent. WithToolIncognito keeps the turn in memory.
	ProcessAsAgent(ctx context.Context, agentID, content, sessionKey, channel, chatID string) (string, error)
	// AgentExecPermission reports whether an agent exists and may use exec now.
	AgentExecPermission(agentID string) (exists, allowed bool)
	// PublishResponseIfNeeded sends response to the outbound bus only when the
	// agent did not already deliver content through the message tool in this round.
	PublishResponseIfNeeded(ctx context.Context, channel, chatID, sessionKey, response string)
	// ChatIsOpen reports whether someone sees messages to the chat right now.
	ChatIsOpen(channel, chatID string) bool
	// ReleaseIncognitoSession drops the messages of an incognito session from memory.
	ReleaseIncognitoSession(sessionKey string)
}

// CronTool provides scheduling capabilities for the agent
type CronTool struct {
	cronService           *cron.CronService
	executor              JobExecutor
	msgBus                *bus.MessageBus
	execTool              *ExecTool
	allowCommand          bool
	execEnabled           bool
	commandAllowedRemotes []string
	chatWait              time.Duration
}

// maxJobErrorRunes limits the output of a failed command in the task list.
const maxJobErrorRunes = 500

// chatReconnectWait covers a reload of the page and a restart of the gateway.
const chatReconnectWait = 15 * time.Second

// SetChatWait changes how long a job waits for its incognito chat to be open.
func (t *CronTool) SetChatWait(wait time.Duration) { t.chatWait = wait }

// NewCronTool creates a new CronTool
// execTimeout: 0 means no timeout, >0 sets the timeout duration
func NewCronTool(
	cronService *cron.CronService, executor JobExecutor, msgBus *bus.MessageBus, workspace string, restrict bool,
	execTimeout time.Duration, config *config.Config,
) (*CronTool, error) {
	allowCommand := true
	execEnabled := true
	var commandAllowedRemotes []string
	if config != nil {
		allowCommand = config.Tools.Cron.AllowCommand
		execEnabled = config.Tools.Exec.Enabled
		commandAllowedRemotes = config.Tools.Cron.CommandAllowedRemotes
	}

	var execTool *ExecTool
	if execEnabled {
		var err error
		execTool, err = NewExecToolWithConfig(workspace, restrict, config)
		if err != nil {
			return nil, fmt.Errorf("unable to configure exec tool: %w", err)
		}
	}

	if execTool != nil {
		execTool.SetTimeout(execTimeout)
	}
	return &CronTool{
		cronService:           cronService,
		executor:              executor,
		msgBus:                msgBus,
		execTool:              execTool,
		allowCommand:          allowCommand,
		execEnabled:           execEnabled,
		commandAllowedRemotes: commandAllowedRemotes,
		chatWait:              chatReconnectWait,
	}, nil
}

// Name returns the tool name
func (t *CronTool) Name() string {
	return "cron"
}

// Description returns the tool description
func (t *CronTool) Description() string {
	return `Schedule, inspect, and update reminders, tasks, or system commands. 
IMPORTANT: When user asks to be reminded or scheduled, you MUST call this tool. 
Use 'at_seconds' for one-time reminders (e.g., 'remind me in 10 minutes' → at_seconds=600). 
Use 'every_seconds' ONLY for recurring tasks (e.g., 'every 2 hours' → every_seconds=7200). 
Use 'cron_expr' for complex recurring schedules. 
Use 'command' to execute shell commands directly.
A task runs while the user is away. Steps that need the user's permission are skipped then, unless the user allowed them for the task on the page Scheduled Tasks of the Web UI. You cannot allow them yourself; tell the user when a task needs it.`
}

// Parameters returns the tool parameters schema
//
//nolint:dupl // Tool parameter schemas intentionally use similar JSON-schema map literals.
func (t *CronTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"add", "list", "get", "update", "remove", "enable", "disable"},
				"description": "Action to perform. Use 'get' before editing and 'update' to change existing jobs without losing their payload. Remote channels can only list/get/update jobs for the current channel/chat_id.",
			},
			"name": map[string]any{
				"type":        "string",
				"description": "Optional job display name for update or add.",
			},
			"message": map[string]any{
				"type":        "string",
				"description": "The reminder/task message to display when triggered. If 'command' is used, this describes what the command does.",
			},
			"command": map[string]any{
				"type":        "string",
				"description": "Optional: Shell command to execute directly (e.g., 'df -h'). If set, the agent will run this command and report output instead of just showing the message. For update, omit to preserve the command or pass an empty string to clear it.",
			},
			"command_confirm": map[string]any{
				"type":        "boolean",
				"description": "Optional explicit confirmation flag for scheduling a shell command. Command execution must also be enabled via tools.cron.allow_command.",
			},
			"at_seconds": map[string]any{
				"type":        "integer",
				"description": "One-time reminder: seconds from now when to trigger (e.g., 600 for 10 minutes later). Use this for one-time reminders like 'remind me in 10 minutes'.",
			},
			"every_seconds": map[string]any{
				"type":        "integer",
				"description": "Recurring interval in seconds (e.g., 3600 for every hour). Use this ONLY for recurring tasks like 'every 2 hours' or 'daily reminder'.",
			},
			"cron_expr": map[string]any{
				"type":        "string",
				"description": "Cron expression for complex recurring schedules (e.g., '0 9 * * *' for daily at 9am). Use this for complex recurring schedules.",
			},
			"job_id": map[string]any{
				"type":        "string",
				"description": "Job ID (for get/update/remove/enable/disable)",
			},
		},
		"required": []string{"action"},
	}
}

// Execute runs the tool with the given arguments
func (t *CronTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	action, ok := args["action"].(string)
	if !ok {
		return ErrorResult("action is required")
	}

	switch action {
	case "add":
		return t.addJob(ctx, args)
	case "list":
		return t.listJobs(ctx)
	case "get":
		return t.getJob(ctx, args)
	case "update":
		return t.updateJob(ctx, args)
	case "remove":
		return t.removeJob(ctx, args)
	case "enable":
		return t.enableJob(ctx, args, true)
	case "disable":
		return t.enableJob(ctx, args, false)
	default:
		return ErrorResult(fmt.Sprintf("unknown action: %s", action))
	}
}

func (t *CronTool) addJob(ctx context.Context, args map[string]any) *ToolResult {
	channel := ToolChannel(ctx)
	chatID := ToolChatID(ctx)

	if channel == "" || chatID == "" {
		return ErrorResult("no session context (channel/chat_id not set). Use this tool in an active conversation.")
	}

	agentID, errResult := t.callingAgent(ctx)
	if errResult != nil {
		return errResult
	}

	message, ok := args["message"].(string)
	if !ok || message == "" {
		return ErrorResult("message is required for add")
	}

	var schedule cron.CronSchedule

	// Check for at_seconds (one-time), every_seconds (recurring), or cron_expr
	atSeconds, hasAt := args["at_seconds"].(float64)
	everySeconds, hasEvery := args["every_seconds"].(float64)
	cronExpr, hasCron := args["cron_expr"].(string)

	// Fix: type assertions return true for zero values, need additional validity checks
	// This prevents LLMs that fill unused optional parameters with defaults (0) from triggering wrong type
	hasAt = hasAt && atSeconds > 0
	hasEvery = hasEvery && everySeconds > 0
	hasCron = hasCron && cronExpr != ""

	// Priority: at_seconds > every_seconds > cron_expr
	if hasAt {
		atMS := time.Now().UnixMilli() + int64(atSeconds)*1000
		schedule = cron.CronSchedule{
			Kind: "at",
			AtMS: &atMS,
		}
	} else if hasEvery {
		everyMS := int64(everySeconds) * 1000
		schedule = cron.CronSchedule{
			Kind:    "every",
			EveryMS: &everyMS,
		}
	} else if hasCron {
		schedule = cron.CronSchedule{
			Kind: "cron",
			Expr: cronExpr,
		}
	} else {
		return ErrorResult("one of at_seconds, every_seconds, or cron_expr is required")
	}

	// GHSA-pv8c-p6jf-3fpp: command scheduling requires a local channel
	// (internal or local web UI). When allow_command is disabled, explicit
	// confirmation is required as an override. Non-command reminders remain
	// open to all channels.
	command, _ := args["command"].(string)
	commandConfirm, _ := args["command_confirm"].(bool)
	if command != "" {
		if !t.execEnabled {
			return ErrorResult("command execution is disabled")
		}
		if !constants.IsLocalCommandChannel(channel) && !isCommandAllowedRemote(channel, chatID, t.commandAllowedRemotes) {
			return ErrorResult(
				"scheduling command execution is restricted to local channels (WebUI/CLI) or configured remote channels",
			)
		}
		if !t.allowCommand && !commandConfirm {
			return ErrorResult("command_confirm=true is required when allow_command is disabled")
		}
		if errResult := t.requireExec(agentID); errResult != nil {
			return errResult
		}
	}

	// Truncate message for job name (max 30 chars)
	messagePreview := utils.Truncate(message, 30)
	incognito := ToolIncognito(ctx)
	if incognito {
		messagePreview = cron.IncognitoJobName
	}

	job, err := t.cronService.AddJobWithPayload(messagePreview, schedule, cron.CronPayload{
		Message: message,
		Command: command,
		Channel: channel,
		To:      chatID,
		AgentID: agentID,

		Incognito: incognito,
	})
	if err != nil {
		return ErrorResult(fmt.Sprintf("Error adding job: %v", err))
	}
	if incognito {
		return SilentResult(fmt.Sprintf("Cron job added (id: %s). %s", job.ID, incognitoJobNote))
	}

	return SilentResult(fmt.Sprintf("Cron job added: %s (id: %s)", job.Name, job.ID))
}

func (t *CronTool) listJobs(ctx context.Context) *ToolResult {
	jobs := t.cronService.ListJobs(false)

	var accessibleJobs []cron.CronJob
	for _, job := range jobs {
		if t.canAccessJob(ctx, &job) {
			accessibleJobs = append(accessibleJobs, job)
		}
	}
	jobs = accessibleJobs

	if len(jobs) == 0 {
		return SilentResult("No scheduled jobs")
	}

	var result strings.Builder
	result.WriteString("Scheduled jobs:\n")
	for _, j := range jobs {
		var scheduleInfo string
		if j.Schedule.Kind == "every" && j.Schedule.EveryMS != nil {
			scheduleInfo = fmt.Sprintf("every %ds", *j.Schedule.EveryMS/1000)
		} else if j.Schedule.Kind == "cron" {
			scheduleInfo = j.Schedule.Expr
		} else if j.Schedule.Kind == "at" {
			scheduleInfo = "one-time"
		} else {
			scheduleInfo = "unknown"
		}
		result.WriteString(fmt.Sprintf("- %s (id: %s, %s)\n", j.Name, j.ID, scheduleInfo))
	}

	return SilentResult(result.String())
}

func (t *CronTool) getJob(ctx context.Context, args map[string]any) *ToolResult {
	jobID, errResult := requiredCronJobID(args, "get")
	if errResult != nil {
		return errResult
	}

	job, ok := t.cronService.GetJob(jobID)
	if !ok {
		return ErrorResult(fmt.Sprintf("Job %s not found", jobID))
	}
	if !t.canAccessJob(ctx, job) {
		return ErrorResult(fmt.Sprintf("Job %s is not accessible from this channel", jobID))
	}

	return SilentResult(formatCronJobJSON(ctx, job))
}

func (t *CronTool) updateJob(ctx context.Context, args map[string]any) *ToolResult {
	jobID, errResult := requiredCronJobID(args, "update")
	if errResult != nil {
		return errResult
	}

	job, ok := t.cronService.GetJob(jobID)
	if !ok {
		return ErrorResult(fmt.Sprintf("Job %s not found", jobID))
	}
	if !t.canAccessJob(ctx, job) {
		return ErrorResult(fmt.Sprintf("Job %s is not accessible from this channel", jobID))
	}

	agentID, errResult := t.callingAgent(ctx)
	if errResult != nil {
		return errResult
	}
	// Even a new time makes a command run when it otherwise would not.
	if job.Payload.Command != "" {
		if errResult := t.requireExec(agentID); errResult != nil {
			return errResult
		}
	}
	_, changesMessage := args["message"]
	_, changesCommand := args["command"]
	if changesMessage || changesCommand {
		// A job runs with the permissions of its owner, so nobody else may decide
		// what it does. Whoever rewrites a job without an owner becomes its owner.
		if owner := job.Payload.AgentID; owner != "" && owner != agentID {
			return ErrorResult(fmt.Sprintf(
				"Job %s belongs to the agent %q. Only that agent can change its message or command. "+
					"You can disable or remove it, or add a job of your own.", jobID, owner))
		}
		job.Payload.AgentID = agentID
		// The user allowed something for the old text.
		job.Payload.Allowed = nil
	}
	_, changesName := args["name"]
	incognito := ToolIncognito(ctx) && (changesMessage || changesCommand || changesName)
	if incognito {
		job.Payload.Incognito = true
	}

	patches := 0

	name, namePresent, nameErr := optionalNonEmptyString(args, "name")
	if nameErr != nil {
		return nameErr
	}
	if namePresent {
		job.Name = name
		patches++
	}

	message, messagePresent, messageErr := optionalNonEmptyString(args, "message")
	if messageErr != nil {
		return messageErr
	}
	if messagePresent {
		job.Payload.Message = message
		patches++
	}

	schedule, hasSchedule, errResult := schedulePatch(args)
	if errResult != nil {
		return errResult
	}
	if hasSchedule {
		job.Schedule = schedule
		job.DeleteAfterRun = schedule.Kind == "at"
		patches++
	}

	command, commandPresent, errResult := optionalString(args, "command")
	if errResult != nil {
		return errResult
	}
	if commandPresent {
		if errResult := t.validateCommandMutation(ctx, args); errResult != nil {
			return errResult
		}
		if errResult := t.requireExec(agentID); errResult != nil {
			return errResult
		}
		job.Payload.Command = command
		patches++
	}

	if incognito {
		job.Name = cron.IncognitoJobName
	}

	if patches == 0 {
		return ErrorResult("at least one update field is required")
	}

	if err := t.cronService.UpdateJob(job); err != nil {
		return ErrorResult(fmt.Sprintf("Error updating job: %v", err))
	}

	updated, _ := t.cronService.GetJob(jobID)
	note := ""
	if incognito {
		note = "\n" + incognitoJobNote
	}
	return SilentResult(fmt.Sprintf("Cron job updated:\n%s%s", formatCronJobJSON(ctx, updated), note))
}

func (t *CronTool) removeJob(ctx context.Context, args map[string]any) *ToolResult {
	jobID, ok := args["job_id"].(string)
	if !ok || jobID == "" {
		return ErrorResult("job_id is required for remove")
	}

	job, ok := t.cronService.GetJob(jobID)
	if !ok {
		return ErrorResult(fmt.Sprintf("Job %s not found", jobID))
	}
	if !t.canAccessJob(ctx, job) {
		return ErrorResult(fmt.Sprintf("Job %s is not accessible from this channel", jobID))
	}

	if t.cronService.RemoveJob(jobID) {
		return SilentResult(fmt.Sprintf("Cron job removed: %s", jobID))
	}
	return ErrorResult(fmt.Sprintf("Job %s not found", jobID))
}

// DescribeJob returns what a job is about, for the question whether it may be changed.
func (t *CronTool) DescribeJob(jobID string) (name, message, command string, ok bool) {
	if t.cronService == nil || jobID == "" {
		return "", "", "", false
	}
	job, ok := t.cronService.GetJob(jobID)
	if !ok {
		return "", "", "", false
	}
	if job.Payload.Incognito {
		return job.Name, "[incognito]", "", true
	}
	return job.Name, job.Payload.Message, job.Payload.Command, true
}

func requiredCronJobID(args map[string]any, action string) (string, *ToolResult) {
	jobID, ok := args["job_id"].(string)
	if !ok || jobID == "" {
		return "", ErrorResult(fmt.Sprintf("job_id is required for %s", action))
	}
	return jobID, nil
}

func optionalNonEmptyString(args map[string]any, key string) (string, bool, *ToolResult) {
	_, present := args[key]
	if !present {
		return "", false, nil
	}
	text, _, errResult := optionalString(args, key)
	if errResult != nil {
		return "", false, errResult
	}
	if strings.TrimSpace(text) == "" {
		return "", false, ErrorResult(fmt.Sprintf("%s cannot be empty", key))
	}
	return text, true, nil
}

func optionalString(args map[string]any, key string) (string, bool, *ToolResult) {
	value, present := args[key]
	if !present {
		return "", false, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", false, ErrorResult(fmt.Sprintf("%s must be a string", key))
	}
	return text, true, nil
}

func schedulePatch(args map[string]any) (cron.CronSchedule, bool, *ToolResult) {
	var schedule cron.CronSchedule
	patches := 0

	if _, present := args["at_seconds"]; present {
		seconds, errResult := positiveSeconds(args, "at_seconds")
		if errResult != nil {
			return cron.CronSchedule{}, false, errResult
		}
		atMS := time.Now().UnixMilli() + seconds*1000
		schedule = cron.CronSchedule{Kind: "at", AtMS: &atMS}
		patches++
	}

	if _, present := args["every_seconds"]; present {
		seconds, errResult := positiveSeconds(args, "every_seconds")
		if errResult != nil {
			return cron.CronSchedule{}, false, errResult
		}
		everyMS := seconds * 1000
		schedule = cron.CronSchedule{Kind: "every", EveryMS: &everyMS}
		patches++
	}

	if _, present := args["cron_expr"]; present {
		cronExpr, ok := args["cron_expr"].(string)
		if !ok {
			return cron.CronSchedule{}, false, ErrorResult("cron_expr must be a string")
		}
		if strings.TrimSpace(cronExpr) == "" {
			return cron.CronSchedule{}, false, ErrorResult("cron_expr cannot be empty")
		}
		schedule = cron.CronSchedule{Kind: "cron", Expr: cronExpr}
		patches++
	}

	if patches > 1 {
		return cron.CronSchedule{}, false, ErrorResult("only one of at_seconds, every_seconds, or cron_expr can be set")
	}
	return schedule, patches == 1, nil
}

func positiveSeconds(args map[string]any, key string) (int64, *ToolResult) {
	value := args[key]
	var seconds int64
	switch v := value.(type) {
	case float64:
		if v != float64(int64(v)) {
			return 0, ErrorResult(fmt.Sprintf("%s must be a positive integer", key))
		}
		seconds = int64(v)
	case int:
		seconds = int64(v)
	case int64:
		seconds = v
	default:
		return 0, ErrorResult(fmt.Sprintf("%s must be a positive integer", key))
	}
	if seconds <= 0 {
		return 0, ErrorResult(fmt.Sprintf("%s must be a positive integer", key))
	}
	return seconds, nil
}

func (t *CronTool) validateCommandMutation(ctx context.Context, args map[string]any) *ToolResult {
	channel := ToolChannel(ctx)
	chatID := ToolChatID(ctx)
	if !t.execEnabled {
		return ErrorResult("command execution is disabled")
	}
	if !constants.IsLocalCommandChannel(channel) && !isCommandAllowedRemote(channel, chatID, t.commandAllowedRemotes) {
		return ErrorResult(
			"updating command execution is restricted to local channels (WebUI/CLI) or configured remote channels",
		)
	}
	commandConfirm, _ := args["command_confirm"].(bool)
	if !t.allowCommand && !commandConfirm {
		return ErrorResult("command_confirm=true is required when allow_command is disabled")
	}
	return nil
}

func (t *CronTool) callingAgent(ctx context.Context) (string, *ToolResult) {
	agentID := strings.TrimSpace(ToolAgentID(ctx))
	if agentID == "" {
		return "", ErrorResult("no agent context. Use this tool in an active conversation.")
	}
	// The turn of an agent that is being deleted may still be running.
	if t.executor != nil {
		if exists, _ := t.executor.AgentExecPermission(agentID); !exists {
			return "", ErrorResult(fmt.Sprintf("the agent %q no longer exists", agentID))
		}
	}
	return agentID, nil
}

// requireExec refuses commands for an agent that could not run them itself.
func (t *CronTool) requireExec(agentID string) *ToolResult {
	if t.executor != nil {
		if _, allowed := t.executor.AgentExecPermission(agentID); allowed {
			return nil
		}
	}
	return ErrorResult("This agent has no exec tool, so it cannot schedule, change or enable commands. " +
		"Schedule a message instead. If a command is needed, ask the user to give this agent exec in the Web UI.")
}

func isCommandAllowedRemote(channel, chatID string, allowed []string) bool {
	if channel == "" {
		return false
	}

	target := channel
	if chatID != "" {
		target = channel + ":" + chatID
	}

	for _, entry := range allowed {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == "*" || entry == channel || entry == target {
			return true
		}
	}

	return false
}

func (t *CronTool) canAccessJob(ctx context.Context, job *cron.CronJob) bool {
	channel := ToolChannel(ctx)
	if constants.IsLocalCommandChannel(channel) {
		return true
	}

	chatID := ToolChatID(ctx)
	if channel == "" || chatID == "" {
		return false
	}
	if job.Payload.Channel != channel || job.Payload.To != chatID {
		return false
	}
	if job.Payload.Command != "" {
		return isCommandAllowedRemote(channel, chatID, t.commandAllowedRemotes)
	}
	return true
}

// incognitoJobNote is for the model, which has to pass it on.
const incognitoJobNote = "Tell the user: the text and time of this task are saved in the task file on this " +
	"computer until it has run or is removed, because it would be lost at a restart otherwise. " +
	"Its result is shown only in this incognito chat and only while the chat is open."

// formatCronJobJSON hides the text of an incognito job from other chats. They would
// store it with their own messages.
func formatCronJobJSON(ctx context.Context, job *cron.CronJob) string {
	if job.Payload.Incognito && !ToolIncognito(ctx) {
		hidden := *job
		if hidden.Payload.Message != "" {
			hidden.Payload.Message = "[incognito]"
		}
		if hidden.Payload.Command != "" {
			hidden.Payload.Command = "[incognito]"
		}
		job = &hidden
	}
	data, err := json.Marshal(job)
	if err != nil {
		return fmt.Sprintf("%+v", *job)
	}
	return string(data)
}

func (t *CronTool) enableJob(ctx context.Context, args map[string]any, enable bool) *ToolResult {
	jobID, ok := args["job_id"].(string)
	if !ok || jobID == "" {
		return ErrorResult("job_id is required for enable/disable")
	}

	job, ok := t.cronService.GetJob(jobID)
	if !ok {
		return ErrorResult(fmt.Sprintf("Job %s not found", jobID))
	}
	if !t.canAccessJob(ctx, job) {
		return ErrorResult(fmt.Sprintf("Job %s is not accessible from this channel", jobID))
	}

	if enable && job.Payload.Command != "" {
		agentID, errResult := t.callingAgent(ctx)
		if errResult == nil {
			errResult = t.requireExec(agentID)
		}
		if errResult != nil {
			return errResult
		}
	}

	updatedJob := t.cronService.EnableJob(jobID, enable)
	if updatedJob == nil {
		return ErrorResult(fmt.Sprintf("Job %s not found", jobID))
	}

	status := "enabled"
	if !enable {
		status = "disabled"
	}
	return SilentResult(fmt.Sprintf("Cron job '%s' %s", updatedJob.Name, status))
}

// commandProblem says why the command of a job must not run. The owner is checked
// every time, because it may have lost exec since the job was scheduled.
func (t *CronTool) commandProblem(owner string) string {
	if !t.execEnabled || t.execTool == nil {
		return "command execution is disabled"
	}
	if owner == "" {
		return "the agent that scheduled it was not saved with the task. Remove the task and let the agent add it again"
	}
	exists, allowed := false, false
	if t.executor != nil {
		exists, allowed = t.executor.AgentExecPermission(owner)
	}
	if !exists {
		return fmt.Sprintf("the agent %q no longer exists", owner)
	}
	if !allowed {
		return fmt.Sprintf("the agent %q is not allowed to use exec", owner)
	}
	return ""
}

func (t *CronTool) publish(channel, chatID, content string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.msgBus.PublishOutbound(ctx, bus.OutboundMessage{
		Context: bus.NewOutboundContext(channel, chatID, ""),
		Content: content,
	})
}

// waitForChat reports whether the chat is open, and gives it a moment to connect.
func (t *CronTool) waitForChat(ctx context.Context, channel, chatID string) bool {
	for deadline := time.Now().Add(t.chatWait); ; {
		if t.executor.ChatIsOpen(channel, chatID) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(t.chatWait/10+time.Millisecond, 250*time.Millisecond)):
		}
	}
}

// ExecuteJob executes a cron job through the agent. The error says why the job failed; it
// is cron.ErrChatClosed when the result of an incognito job was dropped.
func (t *CronTool) ExecuteJob(ctx context.Context, job *cron.CronJob) error {
	// Get channel/chatID from job payload
	channel := job.Payload.Channel
	chatID := job.Payload.To

	// Default values if not set
	if channel == "" {
		channel = "cli"
	}
	if chatID == "" {
		chatID = "direct"
	}

	// Execute command if present
	if job.Payload.Command != "" {
		if problem := t.commandProblem(job.Payload.AgentID); problem != "" {
			t.publish(channel, chatID, "Error executing scheduled command: "+problem)
			return errors.New(problem)
		}

		args := map[string]any{
			"action":    "run",
			"command":   job.Payload.Command,
			"__channel": channel,
			"__chat_id": chatID,
		}

		result := t.execTool.Execute(ctx, args)
		var output string
		if result.IsError {
			output = fmt.Sprintf("Error executing scheduled command: %s", result.ForLLM)
		} else {
			output = fmt.Sprintf("Scheduled command '%s' executed:\n%s", job.Payload.Command, result.ForLLM)
		}

		// A command has effects besides its output, so it also ran for a closed chat.
		if job.Payload.Incognito && !t.waitForChat(ctx, channel, chatID) {
			return cron.ErrChatClosed
		}
		t.publish(channel, chatID, output)
		if result.IsError {
			return errors.New(utils.Truncate(result.ForLLM, maxJobErrorRunes))
		}
		return nil
	}

	if job.Payload.Incognito {
		if !t.waitForChat(ctx, channel, chatID) {
			return cron.ErrChatClosed
		}
		ctx = WithToolIncognito(ctx, true)
	}

	// Without this check the turn would fall back to the default agent.
	if owner := job.Payload.AgentID; owner != "" {
		if exists, _ := t.executor.AgentExecPermission(owner); !exists {
			t.publish(channel, chatID, fmt.Sprintf(
				"The scheduled task %q did not run: the agent %q no longer exists.", job.Name, owner))
			return fmt.Errorf("the agent %q no longer exists", owner)
		}
	}

	if err := t.cronService.ClearSkipped(job.ID); err != nil && !errors.Is(err, cron.ErrJobNotFound) {
		logger.WarnCF("cron", "Could not clear the skipped steps of a task",
			map[string]any{"job_id": job.ID, "error": err.Error()})
	}
	ctx = permission.WithUnattended(ctx, &permission.Unattended{
		Allowed: job.Payload.Allowed,
		Skip: func(step permission.Skipped) {
			if err := t.cronService.AddSkipped(job.ID, step); err != nil && !errors.Is(err, cron.ErrJobNotFound) {
				logger.WarnCF("cron", "Could not store a skipped step of a task",
					map[string]any{"job_id": job.ID, "error": err.Error()})
			}
		},
	})

	sessionKey := session.CronRunPrefix(job.ID) + uuid.New().String()

	if job.Payload.Incognito {
		defer t.executor.ReleaseIncognitoSession(sessionKey)
	}

	// Call agent with the job message
	response, err := t.executor.ProcessAsAgent(
		ctx,
		job.Payload.AgentID,
		job.Payload.Message,
		sessionKey,
		channel,
		chatID,
	)
	if err != nil {
		return err
	}

	if job.Payload.Incognito && !t.waitForChat(ctx, channel, chatID) {
		return cron.ErrChatClosed
	}
	if response != "" {
		t.executor.PublishResponseIfNeeded(ctx, channel, chatID, sessionKey, response)
	}
	return nil
}
