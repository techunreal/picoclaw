package agent

import (
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
)

func applySessionMemoryPreference(
	req *PromptBuildRequest,
	sessions session.SessionStore,
	sessionKey string,
) {
	if req == nil || sessions == nil || strings.TrimSpace(sessionKey) == "" {
		return
	}
	store, ok := sessions.(session.SessionMemoryPreferenceStore)
	if !ok {
		return
	}
	enabled, found := store.GetSessionMemoryEnabled(sessionKey)
	if !found {
		return
	}
	req.MemoryEnabled = &enabled
}

func promptBuildRequestForTurn(
	ts *turnState,
	history []providers.Message,
	summary string,
	currentMessage string,
	media []string,
	cfg *config.Config,
) PromptBuildRequest {
	req := PromptBuildRequest{
		History:           history,
		Summary:           summary,
		CurrentMessage:    currentMessage,
		Media:             append([]string(nil), media...),
		SentAt:            ts.inputMessage().CreatedAt,
		Channel:           ts.channel,
		ChatID:            ts.chatID,
		SenderID:          ts.opts.Dispatch.SenderID(),
		SenderDisplayName: ts.opts.SenderDisplayName,
		ActiveSkills:      activeSkillNames(ts.agent, ts.opts),
		Overlays:          promptOverlaysForOptions(ts.opts),
	}
	if ts.opts.InputOrigin != "" { // the runtime wrote it
		req.SenderID, req.SenderDisplayName = "", ""
	}
	hasCallableTools := true
	if ts.profile.Enabled {
		hasCallableTools = turnProfileHasCallableTools(
			ts.profile, ts.agent.Tools.UsableBy(ts.agent.Provider, ts.agent.Tools.ToProviderDefs()))
	}
	if turnProfileSystemPromptOff(ts.profile) {
		req.SuppressDefaultSystemPrompt = true
		req.SuppressSkillContext = true
		req.ToolUseFallback = hasCallableTools
	}
	if ts.profile.Enabled && !hasCallableTools {
		req.SuppressToolUseRule = true
	}
	if turnProfileSkillsOff(ts.profile) {
		req.SuppressSkillContext = true
	}
	if turnProfileCustomSkills(ts.profile) {
		req.AllowedSkills = append([]string(nil), ts.profile.AllowedSkills...)
	}
	if ts.profile.Enabled && ts.profile.ToolsMode == config.TurnProfileModeCustom {
		req.AllowedTools = append([]string(nil), ts.profile.AllowedTools...)
	}
	// A sub-agent has a session of its own, which knows nothing of the choice in the chat.
	if root := ts.root(); root.agent != nil {
		applySessionMemoryPreference(&req, root.agent.Sessions, root.sessionKey)
	}
	req.Incognito = ts.isIncognito()
	if !ts.opts.NoHistory {
		req.SessionKey = ts.sessionKey
	}
	return req
}

func applyInboundMemoryPreference(
	sessions session.SessionStore,
	sessionKey string,
	raw map[string]string,
) {
	if sessions == nil || strings.TrimSpace(sessionKey) == "" {
		return
	}
	value := strings.ToLower(strings.TrimSpace(raw["memory_enabled"]))
	if value != "true" && value != "false" {
		return
	}
	store, ok := sessions.(session.SessionMemoryPreferenceStore)
	if !ok {
		return
	}
	enabled := value == "true"
	_ = store.SetSessionMemoryEnabled(sessionKey, &enabled)
}

func isIncognitoMessage(raw map[string]string) bool {
	switch strings.ToLower(strings.TrimSpace(raw["incognito"])) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isIncognitoSession(sessions session.SessionStore, sessionKey string) bool {
	store, ok := sessions.(session.EphemeralSessionStore)
	return ok && store.IsSessionEphemeral(sessionKey)
}

// isIncognito also covers child turns: they have their own session, but inherit
// the inbound context of the incognito chat.
func (ts *turnState) isIncognito() bool {
	if inbound := ts.opts.Dispatch.InboundContext; inbound != nil && isIncognitoMessage(inbound.Raw) {
		return true
	}
	return ts.agent != nil && isIncognitoSession(ts.agent.Sessions, ts.sessionKey)
}

// errorForLog hides the errors of incognito turns. A provider can repeat the request in them.
func (ts *turnState) errorForLog(err error) string { return ts.textForLog(err.Error()) }

// textForLog hides what the user, the model or a tool wrote in an incognito chat.
func (ts *turnState) textForLog(text string) string {
	if ts.isIncognito() {
		return tools.IncognitoLogText
	}
	return text
}

func applyInboundIncognito(
	sessions session.SessionStore,
	sessionKey string,
	raw map[string]string,
) {
	if sessions == nil || strings.TrimSpace(sessionKey) == "" {
		return
	}
	if !isIncognitoMessage(raw) {
		return
	}
	store, ok := sessions.(session.EphemeralSessionStore)
	if !ok {
		return
	}
	store.SetSessionEphemeral(sessionKey, true)
}

func promptBuildRequestForProcessOptions(
	agent *AgentInstance,
	opts processOptions,
	history []providers.Message,
	summary string,
	currentMessage string,
	media []string,
) PromptBuildRequest {
	req := PromptBuildRequest{
		History:           history,
		Summary:           summary,
		CurrentMessage:    currentMessage,
		Media:             append([]string(nil), media...),
		Channel:           opts.Channel,
		ChatID:            opts.ChatID,
		SenderID:          opts.SenderID,
		SenderDisplayName: opts.SenderDisplayName,
		ActiveSkills:      activeSkillNames(agent, opts),
		Overlays:          promptOverlaysForOptions(opts),
	}
	profile := opts.TurnProfile
	hasCallableTools := true
	if profile.Enabled && agent != nil {
		hasCallableTools = turnProfileHasCallableTools(
			profile, agent.Tools.UsableBy(agent.Provider, agent.Tools.ToProviderDefs()))
	}
	if turnProfileSystemPromptOff(profile) {
		req.SuppressDefaultSystemPrompt = true
		req.SuppressSkillContext = true
		req.ToolUseFallback = hasCallableTools
	}
	if profile.Enabled && !hasCallableTools {
		req.SuppressToolUseRule = true
	}
	if turnProfileSkillsOff(profile) {
		req.SuppressSkillContext = true
	}
	if turnProfileCustomSkills(profile) {
		req.AllowedSkills = append([]string(nil), profile.AllowedSkills...)
	}
	if profile.Enabled && profile.ToolsMode == config.TurnProfileModeCustom {
		req.AllowedTools = append([]string(nil), profile.AllowedTools...)
	}
	if agent != nil {
		sessionKey := opts.Dispatch.SessionKey
		if strings.TrimSpace(sessionKey) == "" {
			sessionKey = opts.SessionKey
		}
		applySessionMemoryPreference(&req, agent.Sessions, sessionKey)
		req.Incognito = isIncognitoSession(agent.Sessions, sessionKey)
		if !opts.NoHistory {
			req.SessionKey = sessionKey
		}
	}
	return req
}

func promptOverlaysForOptions(opts processOptions) []PromptPart {
	systemPrompt := strings.TrimSpace(opts.SystemPromptOverride)
	if systemPrompt == "" {
		return nil
	}

	return []PromptPart{
		{
			ID:      "instruction.subturn_profile",
			Layer:   PromptLayerInstruction,
			Slot:    PromptSlotWorkspace,
			Source:  PromptSource{ID: PromptSourceSubTurnProfile, Name: "subturn.profile"},
			Title:   "SubTurn System Instructions",
			Content: systemPrompt,
			Stable:  false,
			Cache:   PromptCacheNone,
		},
	}
}

func promptContentBlock(part PromptPart, cache *providers.CacheControl) providers.ContentBlock {
	if cache == nil {
		cache = cacheControlForPromptPart(part)
	}
	return providers.ContentBlock{
		Type:         "text",
		Text:         part.Content,
		CacheControl: cache,
		PromptLayer:  string(part.Layer),
		PromptSlot:   string(part.Slot),
		PromptSource: string(part.Source.ID),
	}
}

func cacheControlForPromptPart(part PromptPart) *providers.CacheControl {
	switch part.Cache {
	case PromptCacheEphemeral:
		return &providers.CacheControl{Type: "ephemeral"}
	default:
		return nil
	}
}

func promptMessageWithMetadata(
	msg providers.Message,
	layer PromptLayer,
	slot PromptSlot,
	source PromptSourceID,
) providers.Message {
	msg.PromptLayer = string(layer)
	msg.PromptSlot = string(slot)
	msg.PromptSource = string(source)
	return msg
}

func promptMessageWithDefaultMetadata(
	msg providers.Message,
	layer PromptLayer,
	slot PromptSlot,
	source PromptSourceID,
) providers.Message {
	if strings.TrimSpace(msg.PromptSource) != "" {
		return msg
	}
	return promptMessageWithMetadata(msg, layer, slot, source)
}

func userPromptMessage(content string, media []string) providers.Message {
	msg := providers.Message{
		Role:    "user",
		Content: content,
	}
	if len(media) > 0 {
		msg.Media = append([]string(nil), media...)
	}
	return promptMessageWithMetadata(msg, PromptLayerTurn, PromptSlotMessage, PromptSourceUserMessage)
}

// inputMessage is the message that started the turn, as the history stores it.
func (ts *turnState) inputMessage() providers.Message {
	msg := userPromptMessage(ts.userMessage, ts.media)
	msg.Origin = ts.opts.InputOrigin
	sentAt := ts.startedAt.Round(0)
	msg.CreatedAt = &sentAt
	if msg.Origin == "" {
		msg.Sender = messageSender(ts.channel, ts.opts.Dispatch.SenderID(), ts.opts.SenderDisplayName)
	}
	return msg
}

func toolResultPromptMessage(content, toolCallID string, media []string) providers.Message {
	msg := providers.Message{
		Role:       "tool",
		Content:    content,
		ToolCallID: toolCallID,
	}
	if len(media) > 0 {
		msg.Media = append([]string(nil), media...)
	}
	return promptMessageWithMetadata(msg, PromptLayerTurn, PromptSlotToolResult, PromptSourceToolResult)
}

func toolImageFollowUpPromptMessage(media []string) providers.Message {
	msg := providers.Message{
		Role:    "user",
		Content: protocoltypes.LoadedImageText,
		Origin:  protocoltypes.OriginRuntime,
	}
	if len(media) > 0 {
		msg.Media = append([]string(nil), media...)
	}
	return promptMessageWithMetadata(msg, PromptLayerTurn, PromptSlotToolResult, PromptSourceToolResult)
}

func steeringPromptMessage(msg providers.Message) providers.Message {
	return promptMessageWithDefaultMetadata(msg, PromptLayerTurn, PromptSlotSteering, PromptSourceSteering)
}

func subTurnResultPromptMessage(content string) providers.Message {
	return promptMessageWithMetadata(
		providers.Message{
			Role: "user", Content: protocoltypes.SubTurnResultPrefix + content, Origin: protocoltypes.OriginRuntime,
		},
		PromptLayerTurn,
		PromptSlotSubTurn,
		PromptSourceSubTurnResult,
	)
}

func interruptPromptMessage(content string) providers.Message {
	return promptMessageWithMetadata(
		providers.Message{Role: "user", Content: content, Origin: protocoltypes.OriginRuntime},
		PromptLayerTurn,
		PromptSlotInterrupt,
		PromptSourceInterrupt,
	)
}
