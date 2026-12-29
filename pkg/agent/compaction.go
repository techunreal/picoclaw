package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

// A chat stays as it is until its prompt fills a percentage of the context, or until the
// user asks for it. Then everything but the newest messages becomes one summary at once, and
// the chat stays as it is again for a long time. The messages themselves are kept: only the
// model reads the summary instead.

const (
	// The messages that stay as they are: the last two turns before the present one, but not
	// more than this.
	keptTurns       = 2
	maxKeptPercent  = 10
	maxKeptTokens   = 20000
	summaryPercent  = 8
	minSummarySize  = 2000
	maxSummarySize  = 16000
	retryAfterSteps = 5 // percent of the room, after a summary that failed or did not help
)

// contextRoom is the size that a prompt can have.
type contextRoom struct {
	usable int // without what is reserved for the answer
	limit  int // from here on the chat is summarized
}

func (a *AgentInstance) contextRoom() contextRoom {
	return newContextRoom(a.ContextWindow, a.MaxTokens, a.SummarizeTokenPercent)
}

func newContextRoom(window, maxTokens, percent int) contextRoom {
	usable := window - maxTokens
	if usable <= 0 { // a mistake in the settings
		usable = window / 2
	}
	if percent <= 0 {
		percent = defaultSummarizePercent
	}
	return contextRoom{usable: usable, limit: usable * min(percent, 100) / 100}
}

func (r contextRoom) kept() int { return min(r.usable*maxKeptPercent/100, maxKeptTokens) }

// summary is how long a summary may be. A small model must not lose its room to it.
func (r contextRoom) summary() int {
	return min(max(r.usable*summaryPercent/100, minSummarySize), maxSummarySize, max(r.usable/4, 1))
}

// compactionMemo keeps a chat from being summarized again with every message.
type compactionMemo struct {
	model   string
	retryAt int  // size of the prompt from which on it is worth another try
	told    bool // the user knows
}

// compactionJob is one attempt to make the prompt of a turn shorter.
type compactionJob struct {
	p      *Pipeline
	ts     *turnState
	exec   *turnExecution // nil when the user asked for it outside of a turn
	defs   []providers.ToolDefinition
	reason ContextCompressReason
	focus  string // what the user wants to keep, after /compact

	history   []providers.Message // what the model reads now, without the system message
	sizes     []int               // estimated size of everything before a position in history
	summary   string
	turnStart int // where the present turn starts in history
	tokens    int // size of the prompt
	room      contextRoom
}

// errNothingToSummarize means that only messages are left that stay as they are.
var errNothingToSummarize = errors.New("there is nothing to summarize yet")

var errSummaryNotShorter = errors.New("the summary is not shorter than the messages")

// fitContext runs before every request of a turn. When the prompt is too large, it is
// rebuilt with a summary. The error says that it does not fit at all.
func (p *Pipeline) fitContext(turnCtx context.Context, ts *turnState, exec *turnExecution) error {
	room := ts.agent.contextRoom()
	tokens := ts.agent.promptTokens(exec.messages, exec.providerToolDefs) + ts.undoNoteTokens()
	key := ts.sessionKey
	if tokens <= room.limit {
		p.al.compactionMemos.Delete(key)
		return nil
	}
	fits := tokens <= room.usable
	model := fmt.Sprintf("%s %d", modelScaleKey(ts.agent.Candidates, ts.agent.Model), room.usable)
	var memo compactionMemo
	if known, ok := p.al.compactionMemos.Load(key); ok && known.(compactionMemo).model == model {
		memo = known.(compactionMemo)
		if fits && tokens < memo.retryAt {
			return nil
		}
	}
	memo.model = model

	job := &compactionJob{
		p: p, ts: ts, exec: exec, defs: exec.providerToolDefs, reason: ContextCompressReasonProactive,
	}
	err := job.run(turnCtx)
	if turnCtx.Err() != nil {
		return turnCtx.Err()
	}
	tokens = ts.agent.promptTokens(exec.messages, exec.providerToolDefs) + ts.undoNoteTokens()
	if err != nil && !errors.Is(err, errNothingToSummarize) && tokens > room.usable {
		if dropErr := job.leaveOutOldest(turnCtx); dropErr == nil {
			tokens = ts.agent.promptTokens(exec.messages, exec.providerToolDefs) + ts.undoNoteTokens()
		}
	}
	if tokens > room.usable {
		shortenNewestResults(ts.agent, exec, tokens-room.limit)
		tokens = ts.agent.promptTokens(exec.messages, exec.providerToolDefs) + ts.undoNoteTokens()
	}
	if tokens > room.usable {
		return newContextBudgetError(ts.agent.ContextWindow, ts.agent.MaxTokens, tokens)
	}
	if tokens <= room.limit {
		p.al.compactionMemos.Delete(key)
		return nil
	}
	memo.retryAt = tokens + room.usable*retryAfterSteps/100
	if !memo.told {
		memo.told = true
		notice := fmt.Sprintf("This chat fills %d%% of the context, and there is not enough left to summarize. "+
			"It goes on as long as it fits.", tokens*100/room.usable)
		if err != nil && !errors.Is(err, errNothingToSummarize) {
			notice = "The older messages of this chat could not be summarized. Nothing was left out; " +
				"PicoClaw tries again when the chat has grown."
		}
		p.al.publishContextNotice(turnCtx, ts, notice)
	}
	p.al.compactionMemos.Store(key, memo)
	return nil
}

// recoverContext runs after the provider refused a prompt as too long, although it seemed to
// fit. It reports whether the prompt is shorter now.
func (p *Pipeline) recoverContext(turnCtx context.Context, ts *turnState, exec *turnExecution) bool {
	before := ts.agent.promptTokens(exec.messages, exec.providerToolDefs)
	job := &compactionJob{
		p: p, ts: ts, exec: exec, defs: exec.providerToolDefs, reason: ContextCompressReasonRetry,
	}
	err := job.run(turnCtx)
	// Leaving messages out is for good. A request for the summary that failed for another reason,
	// such as a wrong setting or no connection, does not show that the chat is too long.
	inDoubt := errors.Is(err, errSummaryRefused) && before <= ts.agent.contextRoom().usable
	if err != nil && turnCtx.Err() == nil && !errors.Is(err, errNothingToSummarize) && !inDoubt {
		err = job.leaveOutOldest(turnCtx)
	}
	if turnCtx.Err() != nil {
		return false
	}
	ts.recordSkillContextSnapshot(skillContextTriggerContextRetryRebuild,
		ts.agent.ContextBuilder.ResolveActiveSkillsForContext(ts.activeSkills))
	if err != nil {
		if !ts.opts.NoHistory && len(job.history) > 0 {
			exec.messages = p.buildMessages(ts, job.history, job.summary, job.turnStart)
			exec.currentTurnStart = len(exec.messages) - (len(job.history) - job.turnStart)
		}
		shortenNewestResults(ts.agent, exec, before/2)
	}
	return ts.agent.promptTokens(exec.messages, exec.providerToolDefs) < before
}

// load reads what the model sees of the chat.
func (j *compactionJob) load(ctx context.Context) error {
	ts := j.ts
	j.room = ts.agent.contextRoom()
	if ts.opts.NoHistory { // a sub-agent or the heartbeat: the turn is all there is
		j.history = slices.DeleteFunc(slices.Clone(j.exec.messages), func(msg providers.Message) bool {
			return msg.Role == "system"
		})
		j.summary = j.exec.summary
	} else {
		resp, err := j.p.ContextManager.Assemble(ctx, &AssembleRequest{SessionKey: ts.sessionKey})
		if err != nil {
			return err
		}
		j.history, j.summary = resp.History, resp.Summary
	}
	j.turnStart = len(j.history)
	if j.exec != nil {
		j.turnStart = ts.messageOfThisTurn(j.history)
		j.tokens = ts.agent.promptTokens(j.exec.messages, j.defs) + ts.undoNoteTokens()
	} else {
		j.tokens = ts.agent.promptTokens(j.p.buildMessages(ts, j.history, j.summary, j.turnStart), j.defs)
	}
	return nil
}

// messageOfThisTurn finds the message that started the turn. What came before it is not part
// of the turn.
func (ts *turnState) messageOfThisTurn(history []providers.Message) int {
	sent := ts.inputMessage().CreatedAt
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "user" && history[i].CreatedAt != nil && history[i].CreatedAt.Equal(*sent) {
			return i
		}
	}
	return len(history) - matchingTurnMessageTail(history, ts.persistedMessagesSnapshot())
}

// size counts messages as the model does. It is asked for many places in a long history, so
// the messages are counted once.
func (j *compactionJob) size(from, to int) int {
	if len(j.sizes) != len(j.history)+1 {
		j.sizes = make([]int, 1, len(j.history)+1)
		for i, msg := range withSentInfo(j.ts.agent.Outside.MarkContent(j.history)) {
			j.sizes = append(j.sizes, j.sizes[i]+EstimateMessageTokens(msg))
		}
	}
	return j.ts.agent.tokens(j.sizes[to] - j.sizes[from])
}

// choose returns the positions of the messages that become a summary, in order.
func (j *compactionJob) choose() []int {
	// The turn that counts is the present one, or the last one while the present one is only
	// a message of the user.
	last, more := j.turnStart, keptTurns
	if lastRole(j.history[j.turnStart:], "assistant") < 0 {
		if before := lastRole(j.history[:j.turnStart], "user"); before >= 0 {
			last, more = before, keptTurns-1
		}
	}
	all, kept := len(j.history), j.room.kept()
	if j.size(last, all) <= kept {
		from := last
		for range more {
			start := lastRole(j.history[:from], "user")
			if start < 0 || j.size(start, all) > kept {
				break
			}
			from = start
		}
		return upTo(from)
	}

	// The turn itself is too long, so its older steps go as well. What the user wrote stays,
	// and so does the newest step of the present turn: the model has not seen its results.
	present := last == j.turnStart
	keep := lastRole(j.history, "assistant")
	if keep <= last || !present && j.size(keep, all) > kept {
		keep = j.turnStart
	}
	for {
		step := lastRole(j.history[:keep], "assistant")
		if step <= last || j.size(step, all) > kept {
			break
		}
		keep = step
	}
	chosen := upTo(last)
	for i := last; i < keep; i++ {
		byUser := j.history[i].Role == "user" && (i == last || !j.history[i].IsSynthetic())
		if !byUser || !present && j.size(i, i+1) > kept/2 {
			chosen = append(chosen, i)
		}
	}
	return chosen
}

func upTo(end int) []int {
	positions := make([]int, end)
	for i := range positions {
		positions[i] = i
	}
	return positions
}

func lastRole(messages []providers.Message, role string) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == role {
			return i
		}
	}
	return -1
}

// run summarizes the older messages and rebuilds the prompt of the turn. When it returns an
// error, nothing has changed.
func (j *compactionJob) run(ctx context.Context) error {
	if err := j.load(ctx); err != nil {
		return err
	}
	chosen := j.choose()
	removed := 0
	for _, i := range chosen {
		removed += j.size(i, i+1)
	}
	if len(chosen) == 0 || removed < minSummarySize/2 && j.reason != ContextCompressReasonManual {
		return errNothingToSummarize
	}
	done := j.p.al.compactionStarted(j.ts)
	defer done()
	text, err := j.summarize(ctx, chosen)
	if err != nil {
		if ctx.Err() == nil {
			logger.WarnCF("agent", "Could not summarize the older messages", map[string]any{
				"session_key": j.ts.sessionKey, "messages": len(chosen), "error": j.ts.errorForLog(err),
			})
		}
		return err
	}
	return j.apply(ctx, chosen, text, 0)
}

// leaveOutOldest is for a chat that does not fit and cannot be summarized.
func (j *compactionJob) leaveOutOldest(ctx context.Context) error {
	chosen := j.choose()
	if len(chosen) == 0 {
		return errNothingToSummarize
	}
	// Whole turns, until half of the room is free.
	tooMany := j.tokens - j.room.usable/2
	if j.reason == ContextCompressReasonRetry { // the model has less room than the settings say
		tooMany = max(tooMany, j.tokens/2)
	}
	count, size := 0, 0
	for count < len(chosen) && (size < tooMany || j.history[chosen[count]].Role != "user") {
		size += j.ts.agent.tokens(EstimateMessageTokens(j.history[chosen[count]]))
		count++
	}
	chosen = chosen[:count]
	text := strings.TrimSpace(fmt.Sprintf("%s\n\n[PicoClaw left out %d older messages here because they could not be "+
		"summarized. You do not know what they said. Say so when it matters.]", j.summary, len(chosen)))
	if err := j.apply(ctx, chosen, text, len(chosen)); err != nil {
		return err
	}
	if j.p.al.showsCompactions(j.ts.channel) && !j.ts.opts.NoHistory {
		return nil // the line in the chat says it
	}
	j.p.al.publishContextNotice(ctx, j.ts, fmt.Sprintf("The context was full and the older messages could not be "+
		"summarized, so the model does not read the %d oldest ones any more. They are still in the chat.", len(chosen)))
	return nil
}

// apply puts a summary in the place of messages, in the store and in the prompt of the turn.
func (j *compactionJob) apply(ctx context.Context, chosen []int, text string, leftOut int) error {
	ts := j.ts
	var rest []providers.Message
	turnStart := j.turnStart
	for i, msg := range j.history {
		if !slices.Contains(chosen, i) {
			rest = append(rest, msg)
		} else if i < j.turnStart {
			turnStart--
		}
	}
	if !ts.opts.NoHistory {
		ts.agent.ContextBuilder.notes.release(ts.sessionKey)
	}
	messages := j.p.buildMessages(ts, rest, text, turnStart)
	after := ts.agent.promptTokens(messages, j.defs)
	if j.exec != nil {
		after += ts.undoNoteTokens()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if leftOut == 0 && after >= j.tokens {
		return errSummaryNotShorter
	}
	view := session.CompactionView{
		ID: "sum_" + uuid.NewString(), CreatedAt: time.Now().UTC(), Summary: text,
		TokensBefore: j.tokens, TokensAfter: after, LeftOut: leftOut,
	}
	stored := !ts.opts.NoHistory && !j.p.al.isTurnForgotten(ts)
	if stored {
		if err := j.p.ContextManager.Summarize(ctx, &SummarizeRequest{
			SessionKey: ts.sessionKey, ID: view.ID, CreatedAt: view.CreatedAt,
			Messages: chosen, Summary: text, Model: ts.agent.Model,
			TokensBefore: j.tokens, TokensAfter: after, LeftOut: leftOut,
		}); err != nil {
			return fmt.Errorf("store the summary: %w", err)
		}
	}
	if j.exec != nil {
		j.exec.history, j.exec.summary, j.exec.messages = rest, text, messages
		j.exec.currentTurnStart = len(messages) - (len(rest) - turnStart)
	}
	j.p.al.emitEvent(runtimeevents.KindAgentContextCompress,
		ts.eventMeta("compact", "turn.context.compress"), ContextCompressPayload{
			Reason: j.reason, SummarizedMessages: len(chosen) - leftOut, DroppedMessages: leftOut,
			RemainingMessages: len(rest), TokensBefore: j.tokens, TokensAfter: after,
		})
	if leftOut == 0 {
		j.p.al.emitEvent(runtimeevents.KindAgentSessionSummarize,
			ts.eventMeta("compact", "turn.session.summarize"), SessionSummarizePayload{
				SummarizedMessages: len(chosen), KeptMessages: len(rest), SummaryLen: len(text),
			})
	}
	logger.InfoCF("agent", "Older messages were summarized", map[string]any{
		"session_key": ts.sessionKey, "reason": string(j.reason), "messages": len(chosen), "left_out": leftOut,
		"remaining": len(rest), "tokens_before": j.tokens, "tokens_after": after,
	})
	j.history, j.sizes, j.summary, j.turnStart, j.tokens = rest, nil, text, turnStart, after
	if stored {
		j.p.al.compactionStored(ts, view)
	}
	return nil
}

// buildMessages makes a prompt from what the model reads of a chat. turnStart is where the
// present turn starts in the history.
func (p *Pipeline) buildMessages(
	ts *turnState, history []providers.Message, summary string, turnStart int,
) []providers.Message {
	req := promptBuildRequestForTurn(ts, history, summary, "", nil, p.Cfg)
	req.ActiveSkills = slices.Clone(ts.agent.ContextBuilder.ResolveActiveSkillsForContext(ts.activeSkills))
	messages := ts.agent.ContextBuilder.BuildMessagesFromPrompt(req)
	if ts.opts.NoHistory { // its files are in the messages already
		return messages
	}
	return resolveMediaRefs(messages, p.MediaStore, p.Cfg.Agents.Defaults.GetMaxMediaSize(),
		len(messages)-(len(history)-turnStart))
}

// shortenNewestResults takes text out of the results that the model has not seen yet. It is
// the last way to make a prompt fit, and only changes what this turn sends.
func shortenNewestResults(agent *AgentInstance, exec *turnExecution, tooMany int) {
	step := lastRole(exec.messages, "assistant")
	if step < 0 || tooMany <= 0 {
		return
	}
	total := 0
	for _, msg := range exec.messages[step+1:] {
		if msg.Role == "tool" {
			total += len([]rune(msg.Content))
		}
	}
	if total == 0 {
		return
	}
	const sample = 10000 // characters
	perToken := sample / float64(max(agent.tokens(EstimateMessageTokens(providers.Message{
		Content: strings.Repeat("x", sample),
	})), 1))
	left := max(float64(total)-float64(tooMany)*perToken, 0) / float64(total)
	exec.messages = slices.Clone(exec.messages)
	for i := step + 1; i < len(exec.messages); i++ {
		if msg := &exec.messages[i]; msg.Role == "tool" {
			msg.Content = shortenMiddle(msg.Content, int(float64(len([]rune(msg.Content)))*left),
				"Ask for a smaller part of it when you need more.")
		}
	}
}

// shortenMiddle keeps the start and the end of a text.
func shortenMiddle(text string, limit int, hint string) string {
	runes := []rune(text)
	limit = max(limit, 400)
	if len(runes) <= limit+200 {
		return text
	}
	head := limit * 2 / 3
	tail := limit - head
	return fmt.Sprintf("%s\n\n[PicoClaw left out %d characters here, because the text is too long for this model. %s]\n\n%s",
		string(runes[:head]), len(runes)-limit, hint, string(runes[len(runes)-tail:]))
}

// compactChat summarizes a chat because the user asked for it.
func (al *AgentLoop) compactChat(
	ctx context.Context, agent *AgentInstance, opts processOptions, focus string,
) (before, after int, err error) {
	agent.findContextWindow(ctx)
	modelMu := agent.modelStateMutex()
	modelMu.RLock()
	defer modelMu.RUnlock()

	opts.UserMessage, opts.Dispatch.UserMessage = "", ""
	ts := newTurnState(agent, opts, al.newTurnEventScope(agent.ID, opts.Dispatch.SessionKey,
		newTurnContext(opts.Dispatch.InboundContext, opts.Dispatch.RouteResult, opts.Dispatch.SessionScope)))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ts.setTurnCancel(cancel)
	al.registerActiveTurn(ts)
	defer al.clearActiveTurn(ts)
	if al.takePendingStop(ts.sessionKey) {
		return 0, 0, context.Canceled
	}
	p := NewPipeline(al)
	job := &compactionJob{
		p: p, ts: ts, reason: ContextCompressReasonManual, focus: focus,
		defs: filterToolsByTurnProfile(agent.Tools.ToProviderDefs(), ts.profile),
	}
	if err := job.load(ctx); err != nil {
		return 0, 0, err
	}
	before = job.tokens
	if err := job.run(ctx); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return before, before, err
	}
	al.compactionMemos.Delete(ts.sessionKey)
	return before, job.tokens, nil
}

// summaryPause waits before a second try when the server was busy. It returns an error when a
// second try makes no sense.
func (j *compactionJob) summaryPause(ctx context.Context, err error) error {
	if _, transient := transientLLMRetryReason(err); !transient {
		return nil
	}
	if providers.IsGraphicsCardFull(err) {
		return err // askModel has waited for it
	}
	usual := 2 * time.Second
	if seconds := j.p.Cfg.Agents.Defaults.LLMRetryBackoffSecs; seconds > 0 {
		usual = time.Duration(seconds) * time.Second
	}
	wait, reason, tooLong := retryWait(err, usual)
	if tooLong != nil {
		return tooLong
	}
	return j.p.al.waitForServer(ctx, j.ts, wait, reason)
}
