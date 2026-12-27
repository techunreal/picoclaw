package agent

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/browser"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

// AskFunc puts a question to the user and waits for the answer. asked is called when the
// question can be answered.
type AskFunc func(ctx context.Context, question permission.Question, asked func()) (permission.Answer, error)

// permissions is what the agent loop needs to ask the user.
type permissions struct {
	store     *permission.Store
	questions *permission.Questions
	chats     *permission.Chats
	// ask is nil when nobody can answer. A step that needs permission is skipped then.
	ask AskFunc
	// jobs has the unattended runs, for the results of their background tasks.
	jobs sync.Map
}

func newPermissions() *permissions {
	return &permissions{
		store: permission.NewStore(""), questions: permission.NewQuestions(), chats: permission.NewChats(),
	}
}

// AskInWebUI uses the permissions of the given file and asks in the Web UI. The gateway
// calls it before it takes the first message.
func (al *AgentLoop) AskInWebUI(path string) {
	al.permissions.store = permission.NewStore(path)
	al.permissions.ask = al.permissions.questions.Ask
	al.finishInterruptedQuestions()
}

// AskWith uses the permissions of the given file and asks with a function of the caller.
// Without a function nobody is there to answer.
func (al *AgentLoop) AskWith(path string, ask AskFunc) {
	al.permissions.store = permission.NewStore(path)
	al.permissions.ask = ask
}

// verdict says whether a call may run.
type verdict struct {
	allowed bool
	// message is what the model gets instead of a result.
	message string
	// ended means that the turn was stopped while it waited.
	ended bool
	// asked is set when the turn waited for the user.
	asked bool
	// readOnly is set for a command that runs because it only reads.
	readOnly *permission.ReadOnlyCommand
}

// permit decides whether a call may run, and waits for the user if it has to. It is the
// last check before the call: hooks cannot go around it.
func (al *AgentLoop) permit(ctx, toolCtx context.Context, ts *turnState, name string, args map[string]any) verdict {
	if ts.agent.Tools.Validate(name, args) != nil {
		return verdict{allowed: true} // it fails without doing anything
	}
	a := ts.actionOf(toolCtx, name, args)
	return al.permitAction(ctx, ts, a)
}

func (al *AgentLoop) permitAction(ctx context.Context, ts *turnState, a action) verdict {
	p, root := al.permissions, ts.root()
	needed := func() bool {
		mode := p.store.Mode()
		if !permission.Needed(mode, a.level, ts.outside.seen()) || root.answerAllows(a.kind) {
			return false
		}
		if a.kind == permission.Commands && mode == permission.Normal {
			if commands, _ := p.chats.Get(root.channel, root.chatID); commands {
				return false
			}
		}
		return a.command == "" || !p.store.IsAllowed(ts.agent.ID, a.folder, a.command)
	}
	if !needed() {
		v := verdict{allowed: true}
		if p.store.Mode() == permission.Normal {
			v.readOnly = a.readOnly
		}
		return v
	}

	if run := root.unattended; run != nil {
		return skipOrAllow(run, a)
	}
	if p.ask == nil {
		return verdict{message: toolshared.PermissionNobodyThere}
	}
	answer, err := al.askUser(ctx, ts, al.questionFor(ts, a, needed))
	switch {
	case err != nil:
		return verdict{ended: true}
	case answer.Withdrawn:
		return verdict{message: toolshared.PermissionWithdrawn}
	case !answer.Allowed():
		return verdict{message: toolshared.PermissionDenied}
	}
	return verdict{allowed: true, asked: true}
}

// toolsAfter returns the tools for a call. While the turn waited, the settings may have
// changed: MCP servers have new connections then, and the agent may have lost the tool.
func (al *AgentLoop) toolsAfter(v verdict, agent *AgentInstance) *tools.ToolRegistry {
	if v.asked {
		if current, ok := al.GetRegistry().GetAgent(agent.ID); ok && current.modelMu != agent.modelMu {
			return current.Tools
		}
	}
	return agent.Tools
}

// askAboutWebsite asks when the browser settings say so, in every mode. It waits like any
// other question.
func (al *AgentLoop) askAboutWebsite(ctx context.Context, ts *turnState, host string) tools.WebsiteAnswer {
	scope := browser.HostScope(host)
	a := action{kind: permission.Websites, name: "website"}
	if scope != browser.ScopePublic {
		a.name += "_" + string(scope)
	}
	a.add("website", host)

	root := ts.root()
	needed := func() bool {
		// "Do not ask" does not open the devices at home.
		return !browser.DefaultApprovals().IsAlwaysAllowed(host) &&
			(scope != browser.ScopePublic || !root.answerAllows(permission.Websites))
	}
	if !needed() {
		return tools.WebsiteAnswer{}
	}
	if root.unattended != nil && root.unattended.Skip != nil {
		root.unattended.Skip(permission.Skipped{Kind: permission.Websites, Action: a.name})
	}
	if root.unattended != nil || al.permissions.ask == nil {
		return tools.WebsiteAnswer{Refusal: toolshared.PermissionNobodyThere}
	}
	question := al.questionFor(ts, a, needed)
	question.Reason = "website"
	question.Decisions = []permission.Decision{permission.AllowOnce, permission.AllowAlways, permission.Deny}
	answer, err := al.askUser(ctx, ts, question)
	switch {
	case err != nil:
		return tools.WebsiteAnswer{Refusal: toolshared.PermissionNobodyThere}
	case answer.Withdrawn:
		return tools.WebsiteAnswer{Refusal: toolshared.PermissionWithdrawn}
	case !answer.Allowed():
		return tools.WebsiteAnswer{Refusal: toolshared.PermissionDenied}
	}
	return tools.WebsiteAnswer{Always: answer.Decision == permission.AllowAlways}
}

func skipOrAllow(run *permission.Unattended, a action) verdict {
	kind := a.kind
	if kind == permission.ProgramFiles {
		kind = permission.Commands
	}
	if slices.Contains(run.Allowed, kind) {
		return verdict{allowed: true}
	}
	if run.Skip != nil {
		run.Skip(permission.Skipped{Kind: kind, Action: a.name})
	}
	return verdict{message: toolshared.PermissionNobodyThere}
}

func (al *AgentLoop) questionFor(ts *turnState, a action, needed func() bool) permission.Question {
	root := ts.root()
	question := permission.Question{
		Kind: a.kind, Action: a.name, Fields: a.fields, Reason: "outside",
		AgentID: ts.agent.ID, AgentName: ts.agent.Name,
		Channel: root.channel, ChatID: root.chatID, SubAgent: ts != root,
		Incognito:  root.isIncognito(),
		Decisions:  []permission.Decision{permission.AllowOnce},
		SessionKey: root.sessionKey, Background: !ts.holdsUpChat(), Needed: needed,
	}
	mode := al.permissions.store.Mode()
	if mode == permission.Restricted {
		question.Reason = "restricted"
	}
	if !root.answerIsOver() {
		question.Decisions = append(question.Decisions, permission.AllowAnswer)
	}
	if a.kind == permission.Commands && mode == permission.Normal {
		question.Decisions = append(question.Decisions, permission.AllowChat)
	}
	if a.command != "" && !root.isIncognito() {
		question.Decisions = append(question.Decisions, permission.AllowAlways)
	}
	question.Decisions = append(question.Decisions, permission.Deny)
	return question
}

// askUser waits for the answer. Meanwhile other chats can work, and the time limits of
// sub-agents stand still. An error means that the turn was stopped.
func (al *AgentLoop) askUser(ctx context.Context, ts *turnState, question permission.Question) (permission.Answer, error) {
	p, root := al.permissions, ts.root()
	goOn := ts.standAside()
	if !question.Background {
		al.setWaiting(root, true)
	}
	answer, err := p.ask(ctx, question, func() {
		// The user may have written while the agent was still working.
		if !question.Background && al.steering != nil && al.steering.hasUserMessage(root.sessionKey) {
			p.questions.Withdraw(root.sessionKey)
			return
		}
		al.tellOtherChannel(ts)
	})
	if resumeErr := goOn(ctx); err == nil {
		err = resumeErr
	}
	if err != nil {
		if !question.Background && ts.root().hardAbortRequested() {
			al.setWaiting(root, false) // stopped by the user, who sees that in the chat
		}
		return answer, err
	}
	if !question.Background {
		al.setWaiting(root, false)
	}
	switch answer.Decision {
	case permission.AllowAnswer:
		root.allowKinds(append([]permission.Kind{question.Kind}, answer.Kinds...))
	case permission.AllowChat:
		p.chats.AllowCommands(root.channel, root.chatID, root.sessionKey)
	case permission.AllowAlways:
		if err := al.allowForGood(question); err != nil {
			logger.ErrorCF("permission", "Could not store a permission; it counts once",
				map[string]any{"error": err.Error()})
		}
	}
	if answer.Allowed() && answer.Decision != permission.AllowOnce {
		p.questions.Recheck()
	}
	return answer, nil
}

func (al *AgentLoop) allowForGood(question permission.Question) error {
	var command, folder string
	for _, field := range question.Fields {
		switch field.Name {
		case "command":
			command = field.Value
		case "folder":
			folder = field.Value
		}
	}
	if question.Action != "command" || command == "" {
		return nil
	}
	return al.permissions.store.Allow(question.AgentID, folder, command)
}

const waitingNotice = "Waiting for your permission. Open PicoClaw's page on your computer or phone to answer. " +
	"A message here is not an answer: it withdraws the question."

// tellOtherChannel writes to a chat that cannot show the question, such as Telegram.
func (al *AgentLoop) tellOtherChannel(ts *turnState) {
	if ts.channel == "" || constants.IsInternalChannel(ts.channel) || constants.IsLocalUIChannel(ts.channel) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := al.bus.PublishOutbound(ctx, outboundMessageForTurn(ts, waitingNotice)); err != nil {
		logger.WarnCF("permission", "Could not tell the chat about a question", map[string]any{"error": err.Error()})
	}
}

// allowKinds covers the rest of the answer, for the turn of the chat and its sub-agents.
func (ts *turnState) allowKinds(kinds []permission.Kind) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.allowedKinds == nil {
		ts.allowedKinds = make(map[permission.Kind]bool)
	}
	for _, kind := range kinds {
		ts.allowedKinds[kind] = true
	}
}

func (ts *turnState) answerAllows(kind permission.Kind) bool {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return !ts.answerOver && (ts.allowAll || ts.allowedKinds[kind])
}

func (ts *turnState) answerIsOver() bool {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.answerOver
}

// forgetFinishedRun drops the permissions of an unattended run once nothing of it works.
func (al *AgentLoop) forgetFinishedRun(sessionKey string) {
	if !al.SessionHasWork(sessionKey) {
		al.permissions.jobs.Delete(sessionKey)
	}
}

// startPermissions prepares the turn of a chat.
func (al *AgentLoop) startPermissions(ctx context.Context, ts *turnState) {
	ts.slot = workerSlotFrom(ctx)
	ts.unattended = permission.UnattendedFrom(ctx)
	if ts.unattended == nil && session.IsCronRun(ts.sessionKey) {
		// The result of a background task, after the run itself has ended.
		run, _ := al.permissions.jobs.Load(ts.sessionKey)
		if ts.unattended, _ = run.(*permission.Unattended); ts.unattended == nil {
			ts.unattended = &permission.Unattended{}
		}
	}
	if ts.unattended == nil && ts.opts.InputOrigin == "" &&
		al.permissions.chats.TakeNextAnswer(ts.channel, ts.chatID) {
		ts.mu.Lock()
		ts.allowAll = true
		ts.mu.Unlock()
	}
}

func (ts *turnState) endPermissions() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.answerOver = true
}

// hasUserMessage reports whether the user wrote something that the agent has not read yet.
// Results of background tasks are in the same queue.
func (sq *steeringQueue) hasUserMessage(scope string) bool {
	sq.mu.Lock()
	defer sq.mu.Unlock()
	for _, msg := range sq.queues[normalizeSteeringScope(scope)] {
		if msg.Role == "user" && msg.Origin == "" {
			return true
		}
	}
	return false
}

// PermissionState is what the Web UI shows.
type PermissionState struct {
	Mode      permission.Mode             `json:"mode"`
	Questions []permission.Question       `json:"questions"`
	Commands  []permission.AllowedCommand `json:"commands"`
	// Chat is about the chat that was asked for.
	Chat struct {
		Commands   bool `json:"commands"`
		NextAnswer bool `json:"next_answer"`
	} `json:"chat"`
}

func (al *AgentLoop) PermissionState(channel, chatID string) PermissionState {
	p := al.permissions
	state := PermissionState{Mode: p.store.Mode(), Questions: p.questions.List(), Commands: p.store.Commands()}
	if state.Commands == nil {
		state.Commands = []permission.AllowedCommand{}
	}
	if chatID != "" {
		state.Chat.Commands, state.Chat.NextAnswer = p.chats.Get(channel, chatID)
	}
	return state
}

// AnswerQuestion passes the user's answer on, see permission.Questions.Resolve.
func (al *AgentLoop) AnswerQuestion(
	id string, answer permission.Answer,
) (question permission.Question, decision permission.Decision, first, known bool) {
	return al.permissions.questions.Resolve(id, answer)
}

func (al *AgentLoop) SetPermissionMode(mode permission.Mode) error {
	if err := al.permissions.store.SetMode(mode); err != nil {
		return err
	}
	logger.InfoCF("permission", "The permission mode was changed", map[string]any{"mode": string(mode)})
	al.permissions.questions.Recheck()
	return nil
}

func (al *AgentLoop) RemoveAllowedCommand(id string) error { return al.permissions.store.Remove(id) }

func (al *AgentLoop) RevokeChatCommands(channel, chatID string) {
	al.permissions.chats.RevokeCommands(channel, chatID)
}

func (al *AgentLoop) SetNextAnswerAllowed(channel, chatID string, on bool) {
	al.permissions.chats.SetNextAnswer(channel, chatID, on)
}

// permitWithoutTurn is for the old loop of sub-agents, which knows neither the chat nor
// what was read there.
func (al *AgentLoop) permitWithoutTurn(agent *AgentInstance) func(context.Context, string, map[string]any) (bool, string) {
	return func(ctx context.Context, name string, args map[string]any) (bool, string) {
		if ts := turnStateFromContext(ctx); ts != nil {
			v := al.permit(ctx, ctx, ts, name, args)
			if v.ended {
				v.message = toolshared.PermissionNobodyThere
			}
			return v.allowed, v.message
		}
		ts := &turnState{agent: agent, channel: tools.ToolChannel(ctx), chatID: tools.ToolChatID(ctx)}
		if permission.Needed(al.permissions.store.Mode(), ts.actionOf(ctx, name, args).level, true) {
			return false, toolshared.PermissionNobodyThere
		}
		return true, ""
	}
}
