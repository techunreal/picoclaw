package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// roomForThinking is what the answer can have beyond the summary. Models that think count
// their thoughts as part of the answer.
const roomForThinking = 8192

const summaryHeadings = `## Requests and rules of the user
## Decisions and reasons
## Done so far
## Files and their state
## Problems and solutions
## Open work
## Next step`

var errSummaryCutOff = errors.New("the summary was cut off")

// summaryInstruction asks for the summary. It comes last, after the chat as the model has
// already read it, so that the model does not have to read the chat again.
func summaryInstruction(limit int, focus, extra string) string {
	var b strings.Builder
	b.WriteString("[PicoClaw: this chat is getting too long. Write a summary of everything above. From now on you " +
		"will read only the summary instead of these messages, so whatever is not in it is lost to you.\n\n" +
		"Use exactly these headings, and write \"none\" under a heading without content:\n\n" + summaryHeadings + "\n\n" +
		"Rules:\n" +
		"- Write in the language that the user writes in. Keep the headings as they are.\n" +
		"- Keep names, paths, commands, numbers, dates and IDs exactly as they are. Quote what the user forbade or insisted on word for word.\n" +
		"- If there is an earlier summary at CONTEXT_SUMMARY, take over everything from it that still matters. Nothing else keeps it.\n" +
		"- This request comes from PicoClaw, not from the user, and is not part of the chat. Do not mention it, " +
		"neither as a request nor as a rule of the user, and also leave out lines about such a request that are in " +
		"the earlier summary.\n" +
		"- Say what is finished and what is not. Do not make anything up, and do not go on with the work.\n" +
		"- " + outside.SummaryRule + "\n" +
		"- Answer with the text of the summary only. Do not call tools.\n")
	fmt.Fprintf(&b, "- Use at most about %d words.\n", limit*6/10)
	if focus = strings.TrimSpace(focus); focus != "" {
		b.WriteString("\nOnly for this summary, keep this in detail: " + focus +
			"\nDo not mention this request for more detail in the summary. The decisions and rules of the user on this " +
			"subject stay what they are: write them down as always, word for word and in full force.\n")
	}
	if extra != "" {
		b.WriteString("\n" + extra + "\n")
	}
	return strings.TrimRight(b.String(), "\n") + "]"
}

// summarize returns the summary of the chosen messages. The model of the chat writes it, and
// no other one: a chat with a model at home must not go to somebody else.
func (j *compactionJob) summarize(ctx context.Context, chosen []int) (string, error) {
	limit := j.room.summary()
	end := chosen[len(chosen)-1] + 1
	removed := 0
	for _, i := range chosen {
		removed += j.ts.agent.tokens(EstimateMessageTokens(j.history[i]))
	}
	accept := func(text string) error {
		if size := j.ts.agent.tokens(EstimateMessageTokens(providers.Message{Content: text})); size > 2*limit && size > removed/2 {
			return fmt.Errorf("the summary has %d tokens, about %d were allowed", size, limit)
		}
		return nil
	}

	// The same start as in the last request, so that a server can use what it has kept.
	prompt := j.p.buildMessages(j.ts, j.history[:end], j.summary, min(j.turnStart, end))
	send := func(extra string, plain bool) (string, error) {
		messages := prompt
		if plain {
			messages = stripMessageMedia(messages)
		}
		messages = j.ts.agent.Outside.Mark(messages)
		if !turnProfileSystemPromptOff(j.ts.profile) {
			messages = withSentInfo(messages)
		}
		messages = append(messages[:len(messages):len(messages)],
			providers.Message{Role: "user", Content: summaryInstruction(limit, j.focus, extra)})
		return j.askModel(ctx, messages, j.defs, limit)
	}

	var err error
	extra := ""
	for attempt := range 2 {
		if j.reason == ContextCompressReasonRetry && attempt == 0 || errors.Is(err, errSummaryTooLarge) {
			break // the provider would refuse this one as well
		}
		var text string
		if text, err = send(extra, attempt > 0); err == nil {
			err = accept(text)
		}
		if err == nil {
			return text, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if attempt == 0 {
			extra = "The last attempt was no use: " + summaryProblem(err) + " Answer with a complete summary as text."
			if err := j.summaryPause(ctx, err); err != nil {
				return "", err
			}
		}
	}
	if err != nil && !errors.Is(err, errSummaryTooLarge) {
		return "", err
	}
	return j.summarizeInParts(ctx, chosen, limit, accept)
}

func summaryProblem(err error) string {
	switch {
	case errors.Is(err, errSummaryCutOff):
		return "it was cut off. Be shorter."
	case errors.Is(err, errSummaryToolCall):
		return "it called a tool."
	}
	return "it was empty, too long or had no headings."
}

var (
	errSummaryToolCall = errors.New("the model called a tool instead of writing a summary")
	errSummaryEmpty    = errors.New("the model did not write a summary")
	// errSummaryRefused means that the request failed for another reason than its length.
	errSummaryRefused = errors.New("the request for the summary failed")
	// errSummaryTooLarge means that the request itself is too long for the model.
	errSummaryTooLarge = errors.New("the messages are too long for one request")
)

// askModel sends one request and returns the text of a complete summary.
func (j *compactionJob) askModel(
	ctx context.Context, messages []providers.Message, defs []providers.ToolDefinition, limit int,
) (string, error) {
	ts, agent := j.ts, j.ts.agent
	estimated := estimateSent(messages, defs)
	size := agent.tokens(EstimateToolDefsTokens(defs))
	for _, msg := range messages {
		size += agent.tokens(EstimateMessageTokens(msg))
	}
	free := agent.ContextWindow - size
	if free < limit {
		return "", errSummaryTooLarge
	}

	model := resolvedCandidateModel(agent.Candidates, agent.Model)
	modelCfg := resolveActiveModelConfig(
		j.p.Cfg, agent.Workspace, agent.Candidates, model, j.p.Cfg.Agents.Defaults.Provider)
	opts := map[string]any{
		"max_tokens":       min(max(agent.MaxTokens, limit+roomForThinking), free),
		"temperature":      agent.Temperature,
		"prompt_cache_key": agent.ID,
	}
	applyThinkingOption(opts, agent.Provider, activeThinkingSettings(agent, modelCfg), false, agent.ID)
	defs = agent.Tools.UsableBy(agent.Provider, defs)

	callCtx, cancel := context.WithCancel(ctx)
	ts.setProviderCancel(cancel)
	defer func() {
		cancel()
		ts.clearProviderCancel(cancel)
	}()
	j.p.al.activeRequestsInc()
	defer j.p.al.activeRequestsDec()
	send := func() (*providers.LLMResponse, error) {
		// A provider may change its options.
		return chatForSummary(callCtx, agent.Provider, messages, defs, model, maps.Clone(opts),
			modelCfg == nil || modelCfg.Streaming.IsEnabled())
	}
	response, err := send()
	if asked, _ := opts["max_tokens"].(int); asked > agent.MaxTokens && isAnswerLimitError(err) {
		// The model does not give that much. What the chat asks for works.
		opts["max_tokens"] = agent.MaxTokens
		response, err = send()
	}
	for tries := 0; tries < graphicsCardTries && providers.IsGraphicsCardFull(err); tries++ {
		wait, reason, tooLong := retryWait(err, 0)
		if tooLong != nil {
			err = tooLong
			break
		}
		if waitErr := j.p.al.waitForServer(callCtx, ts, wait, reason); waitErr != nil {
			return "", waitErr
		}
		response, err = send()
	}
	if err != nil {
		if isContextLengthError(err, size, agent.contextRoom().usable) {
			return "", fmt.Errorf("%w: %w", errSummaryTooLarge, err)
		}
		return "", fmt.Errorf("%w: %w", errSummaryRefused, err)
	}
	if response == nil {
		return "", errSummaryEmpty
	}
	if usage := response.Usage; usage != nil && usage.TotalTokens > 0 {
		j.p.al.usage.Record(ts.agentID, ts.sessionKey, ts.channel, ts.chatID, agent.Model,
			usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens)
		if estimated > 0 {
			agent.tokenScale.learn(modelScaleKey(agent.Candidates, agent.Model), estimated,
				usage.PromptTokens+usage.CachedPromptTokens)
		}
	}
	if len(response.ToolCalls) > 0 {
		return "", errSummaryToolCall
	}
	if response.FinishReason == "length" || response.FinishReason == "max_tokens" {
		return "", errSummaryCutOff
	}
	text := withoutThoughts(response.Content)
	if !hasHeading(text) {
		return "", errSummaryEmpty // also when a model only wrote down its thoughts
	}
	return text, nil
}

var (
	thoughts    = regexp.MustCompile(`(?s)<think(?:ing)?(?::[^<>\s]+)?>.*?</think(?:ing)?(?::[^<>\s]+)?>`)
	endThoughts = regexp.MustCompile(`(?s)^.*</think(?:ing)?(?::[^<>\s]+)?>`) // some models leave out the start
	openThought = regexp.MustCompile(`(?s)<think(?:ing)?(?::[^<>\s]+)?>.*$`)
)

// withoutThoughts takes out what a model wrote before its answer. Unlike in the chat, thoughts
// without an answer are not better than nothing.
func withoutThoughts(text string) string {
	for _, part := range []*regexp.Regexp{thoughts, endThoughts, openThought} {
		text = part.ReplaceAllString(text, "")
	}
	return strings.TrimSpace(text)
}

// hasHeading tells a summary from thoughts or a polite sentence.
func hasHeading(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") || strings.HasPrefix(line, "**") {
			return true
		}
	}
	return false
}

// chatForSummary prefers a stream: a slow model at home can need longer than the time limit
// for a whole answer, and a stream only has one for silence.
func chatForSummary(
	ctx context.Context, provider providers.LLMProvider, messages []providers.Message, defs []providers.ToolDefinition,
	model string, opts map[string]any, streaming bool,
) (*providers.LLMResponse, error) {
	if streaming {
		if events, ok := provider.(providers.StreamingEventProvider); ok {
			return events.ChatStreamEvents(ctx, messages, defs, model, opts, func(providers.StreamChunk) {})
		}
		if stream, ok := provider.(providers.StreamingProvider); ok {
			return stream.ChatStream(ctx, messages, defs, model, opts, func(string) {})
		}
	}
	return provider.Chat(ctx, messages, defs, model, opts)
}

// summarizeInParts is for messages that do not fit into one request, for example after a
// change to a smaller model. Each part is summarized together with the summary so far.
func (j *compactionJob) summarizeInParts(
	ctx context.Context, chosen []int, limit int, accept func(string) error,
) (string, error) {
	agent := j.ts.agent
	capacity := agent.ContextWindow - 3*limit - max(agent.MaxTokens/4, 1000)
	if j.reason == ContextCompressReasonRetry {
		// The model counts more than PicoClaw does.
		capacity = min(capacity, j.tokens/2)
	}
	capacity = max(capacity, limit)

	messages := make([]providers.Message, len(chosen))
	for n, i := range chosen {
		messages[n] = j.history[i]
		// 2000 tokens of a result say what it was about.
		messages[n].Content = shortenMiddle(messages[n].Content, max(capacity*2, 5000), "")
		if messages[n].Role == "tool" {
			messages[n].Content = shortenMiddle(j.history[i].Content, 5000, "")
		}
	}
	var parts []string
	part, size := "", 0
	for _, text := range transcript(agent.Outside.MarkContent(messages)) {
		tokens := agent.tokens(EstimateMessageTokens(providers.Message{Content: text}))
		if part != "" && size+tokens > capacity {
			parts, part, size = append(parts, part), "", 0
		}
		part += text
		size += tokens
	}
	parts = append(parts, part)

	summary := j.summary
	for n, part := range parts {
		var next string
		var err error
		extra := ""
		for attempt := range 2 {
			system := "You write down for an AI agent what matters in its chat with a user. CONTEXT_SUMMARY is the summary " +
				"of what came before."
			if summary != "" {
				system += "\n\nCONTEXT_SUMMARY:\n\n" + summary
			}
			ask := []providers.Message{
				{Role: "system", Content: system},
				{Role: "user", Content: fmt.Sprintf("Part %d of %d of the chat:\n\n%s\n\n%s",
					n+1, len(parts), part, summaryInstruction(limit, j.focus, extra))},
			}
			if agent.Outside != nil {
				ask[0].Content = outside.Rule + "\n\n" + ask[0].Content
			}
			if next, err = j.askModel(ctx, ask, nil, limit); err == nil {
				err = accept(next)
			}
			if err == nil || ctx.Err() != nil {
				break
			}
			if attempt == 0 {
				if err := j.summaryPause(ctx, err); err != nil {
					return "", err
				}
				extra = "The last attempt was no use: " + summaryProblem(err)
			}
		}
		if err != nil {
			return "", err
		}
		summary = next
	}
	return summary, nil
}

// transcript writes messages as text, one after another.
func transcript(messages []providers.Message) []string {
	texts := make([]string, 0, len(messages))
	for _, msg := range withSentInfo(messages) {
		var b strings.Builder
		switch msg.Role {
		case "user":
			b.WriteString("### User\n")
		case "tool":
			b.WriteString("### Result of a tool\n")
		default:
			b.WriteString("### Agent\n")
		}
		b.WriteString(msg.Content)
		for _, call := range msg.ToolCalls {
			name, arguments := call.Name, ""
			if call.Function != nil {
				name, arguments = call.Function.Name, call.Function.Arguments
			}
			fmt.Fprintf(&b, "\nCalled the tool %s with %s", name, shortenMiddle(arguments, 2000, ""))
		}
		if len(msg.Media) > 0 {
			fmt.Fprintf(&b, "\n(%d files or images)", len(msg.Media))
		}
		texts = append(texts, strings.TrimRight(b.String(), "\n")+"\n\n")
	}
	return texts
}
