package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/isolation"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// agentModelSnapshot is a consistent copy of the agent's LLM configuration.
// Read-only APIs and command handlers use it; turns are protected by the model
// read lock held for their whole lifetime in runTurn.
type agentModelSnapshot struct {
	Provider                providers.LLMProvider
	Model                   string
	Candidates              []providers.FallbackCandidate
	CandidateProviders      map[string]providers.LLMProvider
	LightProvider           providers.LLMProvider
	LightCandidates         []providers.FallbackCandidate
	ContextWindow           int
	MaxTokens               int
	SummarizeTokenPercent   int
	ThinkingLevel           ThinkingLevel
	ThinkingLevelConfigured bool
}

// AgentInstance represents a fully configured agent with its own workspace,
// session manager, context builder, and tool registry.
type AgentInstance struct {
	modelMu                 *sync.RWMutex
	switchMu                *sync.Mutex
	modelSnapshot           *atomic.Pointer[agentModelSnapshot]
	contextGuess            *atomic.Pointer[contextGuess] // nil inside when the size is known
	ID                      string
	Name                    string
	Model                   string
	Fallbacks               []string
	Workspace               string
	MaxIterations           int
	MaxTokens               int
	Temperature             float64
	ThinkingLevel           ThinkingLevel
	ThinkingLevelConfigured bool
	ContextWindow           int
	SummarizeTokenPercent   int
	tokenScale              *tokenScale
	Provider                providers.LLMProvider
	Sessions                session.SessionStore
	ContextBuilder          *ContextBuilder
	Tools                   *tools.ToolRegistry
	Definition              AgentContextDefinition
	Subagents               *config.SubagentsConfig
	SkillsFilter            []string
	MCPServerAllowlist      map[string]struct{}
	// Outside marks text from outside in what goes to the model. Nil when switched off.
	Outside         *outside.Marker
	Candidates      []providers.FallbackCandidate
	ImageCandidates []providers.FallbackCandidate

	// Router is non-nil when model routing is configured and the light model
	// was successfully resolved. It scores each incoming message and decides
	// whether to route to LightCandidates or stay with Candidates.
	Router *routing.Router
	// LightCandidates holds the resolved provider candidates for the light model.
	// Pre-computed at agent creation to avoid repeated model_list lookups at runtime.
	LightCandidates []providers.FallbackCandidate
	// LightProvider is the concrete provider instance for the configured light model.
	// It is only used when routing selects the light tier for a turn.
	LightProvider providers.LLMProvider
	// CandidateProviders maps candidate identity keys to per-candidate LLMProvider
	// instances. Config-index keys preserve duplicate model_list entries while
	// provider/model keys remain available for callers without a config identity.
	CandidateProviders map[string]providers.LLMProvider
}

var fallbackAgentModelMu sync.RWMutex

type unavailableLLMProvider struct {
	model string
	err   error
}

func (p *unavailableLLMProvider) Chat(
	context.Context,
	[]providers.Message,
	[]providers.ToolDefinition,
	string,
	map[string]any,
) (*providers.LLMResponse, error) {
	return nil, &providers.FailoverError{
		Reason:  providers.FailoverNetwork,
		Model:   p.model,
		Wrapped: p.err,
	}
}

func (p *unavailableLLMProvider) GetDefaultModel() string { return p.model }

// NewAgentInstance creates an agent instance from config.
func NewAgentInstance(
	agentCfg *config.AgentConfig,
	defaults *config.AgentDefaults,
	cfg *config.Config,
	provider providers.LLMProvider,
) *AgentInstance {
	if cfg != nil {
		// Keep the subprocess isolation runtime aligned with the latest loaded config
		// before any tools or providers start spawning child processes.
		isolation.Configure(cfg)
	}

	workspace := resolveAgentWorkspace(agentCfg, defaults)
	os.MkdirAll(workspace, 0o755)

	// The default workspace's skills directory is shared by every agent. It is
	// read once instead of being copied into each agent workspace.
	sharedWorkspace := expandHome(defaults.Workspace)
	personaMode := !sameWorkspacePath(workspace, sharedWorkspace)
	sharedSkills := filepath.Join(sharedWorkspace, "skills")
	if filepath.Clean(sharedSkills) == filepath.Clean(filepath.Join(workspace, "skills")) {
		sharedSkills = ""
	}

	definition := loadAgentDefinition(workspace)

	model := resolveAgentModel(agentCfg, defaults, definition)
	fallbacks := resolveAgentFallbacks(agentCfg, defaults)

	restrict := defaults.RestrictToWorkspace
	readRestrict := restrict && !defaults.AllowReadOutsideWorkspace

	// Compile path whitelist patterns from config.
	allowReadPaths := buildAllowReadPatterns(cfg)
	allowWritePaths := compilePatterns(cfg.Tools.AllowWritePaths)
	if sharedSkills != "" {
		// Agents may read and create shared skills so one agent can add a skill
		// that every other agent sees.
		allowReadPaths = appendPathPattern(allowReadPaths, sharedSkills)
		allowWritePaths = appendPathPattern(allowWritePaths, sharedSkills)
	}
	agentToolAllowlist := resolveAgentToolAllowlist(definition)
	agentMCPServerAllowlist := resolveAgentMCPServerAllowlist(definition)

	toolsRegistry := tools.NewToolRegistry()
	toolsRegistry.SetAllowlist(agentToolAllowlist)

	if cfg.Tools.IsToolEnabled("read_file") {
		maxReadFileSize := cfg.Tools.ReadFile.MaxReadFileSize
		switch cfg.Tools.ReadFile.EffectiveMode() {
		case config.ReadFileModeLines:
			toolsRegistry.Register(tools.NewReadFileLinesTool(workspace, readRestrict, maxReadFileSize, allowReadPaths))
		default:
			toolsRegistry.Register(tools.NewReadFileBytesTool(workspace, readRestrict, maxReadFileSize, allowReadPaths))
		}
	}
	// Every tool that saves a file the model chooses gets the guard.
	writeGuard := newFileWriteGuard(cfg, workspace)
	changeKeeper := newChangeKeeper(cfg, workspace)
	if cfg.Tools.IsToolEnabled("edit_file") {
		editTool := tools.NewEditFileTool(workspace, restrict, allowWritePaths)
		editTool.SetWriteGuard(writeGuard)
		editTool.SetChangeKeeper(changeKeeper)
		toolsRegistry.Register(editTool)
	}
	if cfg.Tools.IsToolEnabled("append_file") {
		appendTool := tools.NewAppendFileTool(workspace, restrict, allowWritePaths)
		appendTool.SetWriteGuard(writeGuard)
		appendTool.SetChangeKeeper(changeKeeper)
		toolsRegistry.Register(appendTool)
	}
	// Build write_file's copy from the registered editors so it steers the agent
	// to edit_file/append_file only when those tools are actually available.
	if cfg.Tools.IsToolEnabled("write_file") {
		writeTool := tools.NewWriteFileTool(workspace, restrict, allowWritePaths)
		writeTool.SetWriteGuard(writeGuard)
		writeTool.SetChangeKeeper(changeKeeper)
		var altTools []string
		if toolsRegistry.HasRegistered("append_file") {
			altTools = append(altTools, "append_file")
		}
		if toolsRegistry.HasRegistered("edit_file") {
			altTools = append(altTools, "edit_file")
		}
		writeTool.SetAlternativeTools(altTools)
		toolsRegistry.Register(writeTool)
	}
	if cfg.Tools.IsToolEnabled("list_dir") {
		toolsRegistry.Register(tools.NewListDirTool(workspace, readRestrict, allowReadPaths))
	}
	if cfg.Tools.IsToolEnabled("exec") {
		execTool, err := tools.NewExecToolWithConfig(workspace, restrict, cfg, allowReadPaths)
		if err != nil {
			logger.ErrorCF("agent", "Failed to initialize exec tool; continuing without exec",
				map[string]any{"error": err.Error()})
		} else {
			toolsRegistry.Register(execTool)
		}
	}
	if cfg.Tools.IsToolEnabled("browser") {
		browserTool, err := tools.NewBrowserTool(workspace, cfg.Tools.Browser)
		if err != nil {
			logger.WarnCF("agent", "Browser tool disabled", map[string]any{
				"error": err.Error(),
			})
		} else {
			toolsRegistry.Register(browserTool)
		}
	}

	sessionsDir := filepath.Join(workspace, "sessions")
	sessions := initSessionStore(sessionsDir)

	mcpDiscoveryActive := agentHasDiscoverableMCPServers(cfg, agentMCPServerAllowlist)
	contextBuilder := NewContextBuilderWithShared(workspace, sharedSkills).
		WithToolDiscovery(
			mcpDiscoveryActive && cfg.Tools.MCP.Discovery.UseBM25,
			mcpDiscoveryActive && cfg.Tools.MCP.Discovery.UseRegex,
		).
		WithSplitOnMarker(cfg.Agents.Defaults.SplitOnMarker)
	SetMemoryEnabled(defaults.Memory.IsEnabled())
	SetMemoryAutoWrite(defaults.Memory.IsAutoWriteEnabled())

	agentID := routing.DefaultAgentID
	agentName := ""
	var subagents *config.SubagentsConfig
	var skillsFilter []string

	if agentCfg != nil {
		agentID = routing.NormalizeAgentID(agentCfg.ID)
		agentName = agentCfg.Name
		if definition.Agent != nil && strings.TrimSpace(definition.Agent.Frontmatter.Name) != "" {
			agentName = strings.TrimSpace(definition.Agent.Frontmatter.Name)
		}
		subagents = agentCfg.Subagents
		skillsFilter = resolveAgentSkillsFilter(agentCfg, definition)
	}
	contextBuilder.WithPersonaMode(personaMode, skillsFilter)
	warnOnUnknownAgentMCPServerDeclarations(agentID, workspace, cfg, definition)

	maxIter := defaults.MaxToolIterations
	if maxIter == 0 {
		maxIter = 20
	}

	maxTokens := resolveModelMaxTokens(cfg, defaults, model)

	contextWindow := defaults.ContextWindow
	modelCfg := providers.FindModelConfigForContext(cfg, model)
	// A per-model context window wins over the global default.
	if modelCfg != nil && modelCfg.ContextWindow > 0 {
		contextWindow = modelCfg.ContextWindow
	}
	if contextWindow == 0 {
		// Ask the endpoint for its advertised context length first (llama.cpp,
		// vLLM, LM Studio and compatible servers expose it in /models).
		if modelCfg != nil {
			contextWindow = providers.DetectModelContextWindow(modelCfg)
			if contextWindow > 0 {
				logger.InfoCF("agent", "Model context window detected", map[string]any{
					"model":   modelCfg.Model,
					"context": contextWindow,
				})
			} else {
				logger.WarnCF("agent", "Model context window not detected; using heuristic", map[string]any{
					"model": modelCfg.Model,
					"base":  modelCfg.APIBase,
				})
			}
		} else {
			logger.WarnCF("agent", "Model config not resolved for context window detection", map[string]any{
				"model": model,
			})
		}
	}
	if contextWindow == 0 {
		// Heuristic base: the global output default, not the per-model
		// override. Lowering a model's output limit must not shrink the
		// assumed window.
		contextWindow = guessContextWindow(defaults)
	}

	temperature := 0.7
	if defaults.Temperature != nil {
		temperature = *defaults.Temperature
	}

	var thinkingLevelStr string
	if mc, err := cfg.GetModelConfig(model); err == nil {
		thinkingLevelStr = mc.ThinkingLevel
	}
	thinkingLevel := parseThinkingLevel(thinkingLevelStr)
	thinkingLevelConfigured := isConfiguredThinkingLevel(thinkingLevelStr)

	summarizeTokenPercent := resolveSummarizePercent(cfg, defaults, model)

	// Resolve fallback candidates
	candidates := resolveModelCandidates(cfg, defaults.Provider, model, fallbacks)
	usesInjectedPrimary := provider != nil &&
		strings.TrimSpace(model) == strings.TrimSpace(defaults.GetModelName())
	if !usesInjectedPrimary && len(candidates) > 0 {
		provider = resolvePrimaryProviderForCandidate(
			cfg,
			workspace,
			agentID,
			candidates[0],
			provider,
		)
	} else if !usesInjectedPrimary {
		provider = resolvePrimaryProviderForAgent(cfg, workspace, agentID, model, provider)
	}
	imageCandidates := resolveModelCandidates(
		cfg,
		defaults.Provider,
		defaults.ImageModel,
		defaults.ImageModelFallbacks,
	)

	candidateProviders := make(map[string]providers.LLMProvider)
	if len(candidates) > 1 {
		inheritPrimaryProviderForCandidates(
			cfg,
			workspace,
			candidates[0],
			candidates[1:],
			provider,
			candidateProviders,
		)
		populateCandidateProvidersFromCandidates(cfg, workspace, candidates[1:], candidateProviders)
	}
	if strings.TrimSpace(defaults.ImageModel) != "" {
		if len(candidates) > 0 {
			inheritPrimaryProviderForCandidates(
				cfg,
				workspace,
				candidates[0],
				imageCandidates,
				provider,
				candidateProviders,
			)
		}
		populateCandidateProvidersFromCandidates(cfg, workspace, imageCandidates, candidateProviders)
	}

	// Model routing setup: pre-resolve light model candidates at creation time
	// to avoid repeated model_list lookups on every incoming message.
	var router *routing.Router
	var lightCandidates []providers.FallbackCandidate
	var lightProvider providers.LLMProvider
	if rc := defaults.Routing; rc != nil && rc.Enabled && rc.LightModel != "" {
		resolved := resolveModelCandidates(cfg, defaults.Provider, rc.LightModel, nil)
		if len(resolved) > 0 {
			lightModelCfg, err := resolvedCandidateModelConfig(cfg, resolved[0], workspace)
			if err != nil {
				logger.WarnCF(
					"agent",
					"Routing light model config invalid; routing disabled",
					map[string]any{
						"light_model": rc.LightModel,
						"agent_id":    agentID,
						"error":       err.Error(),
					},
				)
			} else {
				lp, _, err := providers.CreateProviderFromConfig(lightModelCfg)
				if err != nil {
					logger.WarnCF("agent", "Routing light model provider init failed; routing disabled",
						map[string]any{"light_model": rc.LightModel, "agent_id": agentID, "error": err.Error()})
				} else {
					router = routing.New(routing.RouterConfig{
						LightModel: rc.LightModel,
						Threshold:  rc.Threshold,
					})
					lightCandidates = resolved
					lightProvider = lp
					populateCandidateProvidersFromCandidates(cfg, workspace, resolved, candidateProviders)
				}
			}
		} else {
			logger.WarnCF("agent", "Routing light model not found; routing disabled",
				map[string]any{"light_model": rc.LightModel, "agent_id": agentID})
		}
	}

	instance := &AgentInstance{
		modelMu:                 &sync.RWMutex{},
		switchMu:                &sync.Mutex{},
		modelSnapshot:           &atomic.Pointer[agentModelSnapshot]{},
		contextGuess:            &atomic.Pointer[contextGuess]{},
		ID:                      agentID,
		Name:                    agentName,
		Model:                   model,
		Fallbacks:               fallbacks,
		Workspace:               workspace,
		MaxIterations:           maxIter,
		MaxTokens:               maxTokens,
		Temperature:             temperature,
		ThinkingLevel:           thinkingLevel,
		ThinkingLevelConfigured: thinkingLevelConfigured,
		ContextWindow:           contextWindow,
		SummarizeTokenPercent:   summarizeTokenPercent,
		tokenScale:              newTokenScale(workspace),
		Provider:                provider,
		Sessions:                sessions,
		ContextBuilder:          contextBuilder,
		Tools:                   toolsRegistry,
		Definition:              definition,
		Subagents:               subagents,
		SkillsFilter:            skillsFilter,
		MCPServerAllowlist:      agentMCPServerAllowlist,
		Candidates:              candidates,
		ImageCandidates:         imageCandidates,
		Router:                  router,
		LightCandidates:         lightCandidates,
		LightProvider:           lightProvider,
		CandidateProviders:      candidateProviders,
		Outside:                 newOutsideMarker(cfg, workspace, readRestrict, contextBuilder),
	}
	instance.contextGuess.Store(newContextGuess(cfg, defaults, model, contextWindow, 0))
	instance.storeModelSnapshotLocked()
	return instance
}

// newOutsideMarker returns nil when the user switched the marking off.
func newOutsideMarker(
	cfg *config.Config, workspace string, readRestrict bool, builder *ContextBuilder,
) *outside.Marker {
	if !cfg.Tools.IsMarkOutsideContentEnabled() {
		return nil
	}
	marker := &outside.Marker{SkillRoots: builder.skillRoots()}
	if readRestrict {
		marker.ReadBase = workspace
	}
	return marker
}

// populateCandidateProvidersFromNames resolves each model name (alias or
// "provider/model") and creates a dedicated LLMProvider for it. Raw references
// reuse endpoint and credential settings from another model of the same provider.
func populateCandidateProvidersFromNames(
	cfg *config.Config,
	workspace string,
	names []string,
	out map[string]providers.LLMProvider,
) {
	if cfg == nil || len(names) == 0 {
		return
	}
	for _, name := range names {
		candidates := resolveModelCandidates(cfg, cfg.Agents.Defaults.Provider, name, nil)
		populateCandidateProvidersFromCandidates(cfg, workspace, candidates, out)
	}
}

func populateCandidateProvidersFromCandidates(
	cfg *config.Config,
	workspace string,
	candidates []providers.FallbackCandidate,
	out map[string]providers.LLMProvider,
) {
	if cfg == nil {
		return
	}
	for _, candidate := range candidates {
		mc, err := resolvedCandidateModelConfig(cfg, candidate, workspace)
		if err != nil {
			logger.WarnCF("agent",
				"fallback provider: no model_list entry found; will inherit primary provider credentials",
				map[string]any{"name": candidate.DisplayName, "error": err.Error()})
			continue
		}
		key := candidateProviderKey(candidate)
		if _, exists := out[key]; exists {
			continue
		}
		p, _, err := providers.CreateProviderFromConfig(mc)
		if err != nil {
			logger.WarnCF("agent", "fallback provider: failed to create provider",
				map[string]any{"model": mc.Model, "error": err.Error()})
			p = &unavailableLLMProvider{model: candidate.Model, err: err}
		}
		out[key] = p
		runtimeKey := providers.ModelKey(candidate.Provider, candidate.Model)
		if _, exists := out[runtimeKey]; !exists {
			out[runtimeKey] = p
		}
	}
}

func candidateProviderKey(candidate providers.FallbackCandidate) string {
	if candidate.ConfigKey != "" {
		return candidate.ConfigKey
	}
	if candidate.ConfigIndex > 0 {
		return fmt.Sprintf("config_index:%d", candidate.ConfigIndex)
	}
	return providers.ModelKey(candidate.Provider, candidate.Model)
}

func inheritPrimaryProviderForCandidates(
	cfg *config.Config,
	workspace string,
	primaryCandidate providers.FallbackCandidate,
	candidates []providers.FallbackCandidate,
	primaryProvider providers.LLMProvider,
	out map[string]providers.LLMProvider,
) {
	if primaryProvider == nil {
		return
	}
	primaryProtocol := providers.NormalizeProvider(primaryCandidate.Provider)
	for _, candidate := range candidates {
		key := candidateProviderKey(candidate)
		if out[key] != nil || providers.NormalizeProvider(candidate.Provider) != primaryProtocol {
			continue
		}
		if !candidateCanInheritProvider(cfg, workspace, candidate) {
			continue
		}
		out[key] = primaryProvider
		runtimeKey := providers.ModelKey(candidate.Provider, candidate.Model)
		if out[runtimeKey] == nil {
			out[runtimeKey] = primaryProvider
		}
	}
}

func candidateCanInheritProvider(
	cfg *config.Config,
	workspace string,
	candidate providers.FallbackCandidate,
) bool {
	modelCfg, err := resolvedCandidateModelConfig(cfg, candidate, workspace)
	return err == nil &&
		strings.TrimSpace(modelCfg.APIBase) == "" &&
		modelCfg.APIKey() == "" &&
		strings.TrimSpace(modelCfg.AuthMethod) == "" &&
		strings.TrimSpace(modelCfg.ConnectMode) == ""
}

func resolvedCandidateModelConfig(
	cfg *config.Config,
	candidate providers.FallbackCandidate,
	workspace string,
) (*config.ModelConfig, error) {
	if candidate.ConfigIndex > 0 && candidate.ConfigIndex <= len(cfg.ModelList) {
		modelCfg := cfg.ModelList[candidate.ConfigIndex-1]
		if modelCfg != nil && !modelCfg.IsVirtual() &&
			(candidate.ConfigKey == "" ||
				modelConfigResolutionKey(cfg.Agents.Defaults.Provider, modelCfg) == candidate.ConfigKey) {
			return resolvedCandidateModelConfigClone(modelCfg, candidate, workspace), nil
		}
	}
	if candidate.ConfigKey != "" {
		for _, modelCfg := range cfg.ModelList {
			if modelCfg == nil || modelCfg.IsVirtual() ||
				modelConfigResolutionKey(cfg.Agents.Defaults.Provider, modelCfg) != candidate.ConfigKey {
				continue
			}
			return resolvedCandidateModelConfigClone(modelCfg, candidate, workspace), nil
		}
	}
	alias := modelAliasFromCandidateIdentityKey(candidate.IdentityKey)
	for _, modelCfg := range cfg.ModelList {
		if modelCfg == nil || modelCfg.IsVirtual() {
			continue
		}
		if alias != "" && modelCfg.ModelName != alias {
			continue
		}
		provider, modelID := modelProviderAndIDForResolution(cfg.Agents.Defaults.Provider, modelCfg)
		if providers.ModelKey(provider, modelID) != providers.ModelKey(candidate.Provider, candidate.Model) {
			continue
		}
		return resolvedCandidateModelConfigClone(modelCfg, candidate, workspace), nil
	}
	return resolvedRuntimeModelConfig(cfg, candidate.DisplayName, workspace)
}

func resolvedCandidateModelConfigClone(
	modelCfg *config.ModelConfig,
	candidate providers.FallbackCandidate,
	workspace string,
) *config.ModelConfig {
	clone := *modelCfg
	if strings.TrimSpace(clone.Provider) == "" {
		inferredProvider, _ := providers.SplitModelProviderAndID(clone.Model, "")
		if inferredProvider == "" {
			clone.Provider = candidate.Provider
		}
	}
	if clone.Workspace == "" {
		clone.Workspace = workspace
	}
	return &clone
}

// resolvePrimaryProviderForAgent resolves a dedicated provider for the active
// primary model when the model points at a model_list entry. This keeps the
// agent's single-candidate path aligned with the selected model's own
// provider/api_base/api_key instead of inheriting the process default provider.
func resolvePrimaryProviderForAgent(
	cfg *config.Config,
	workspace string,
	agentID string,
	model string,
	fallback providers.LLMProvider,
) providers.LLMProvider {
	model = strings.TrimSpace(model)
	if cfg == nil || model == "" {
		return fallback
	}

	modelCfg, err := resolvedRuntimeModelConfig(cfg, model, workspace)
	if err != nil {
		return fallback
	}

	resolvedProvider, _, err := providers.CreateProviderFromConfig(modelCfg)
	if err != nil {
		logger.WarnCF("agent", "Primary model provider init failed",
			map[string]any{
				"agent_id": agentID,
				"model":    model,
				"error":    err.Error(),
			})
		return &unavailableLLMProvider{model: model, err: err}
	}
	if resolvedProvider == nil {
		return &unavailableLLMProvider{
			model: model,
			err:   fmt.Errorf("primary model %q initialized without a provider", model),
		}
	}
	return resolvedProvider
}

func resolvePrimaryProviderForCandidate(
	cfg *config.Config,
	workspace string,
	agentID string,
	candidate providers.FallbackCandidate,
	fallback providers.LLMProvider,
) providers.LLMProvider {
	if candidate.ConfigKey == "" && candidate.ConfigIndex == 0 {
		return fallback
	}
	modelCfg, err := resolvedCandidateModelConfig(cfg, candidate, workspace)
	if err != nil {
		return &unavailableLLMProvider{model: candidate.Model, err: err}
	}
	resolvedProvider, _, err := providers.CreateProviderFromConfig(modelCfg)
	if err != nil {
		logger.WarnCF("agent", "Primary model provider init failed",
			map[string]any{"agent_id": agentID, "model": candidate.DisplayName, "error": err.Error()})
		return &unavailableLLMProvider{model: candidate.Model, err: err}
	}
	if resolvedProvider == nil {
		return &unavailableLLMProvider{
			model: candidate.Model,
			err:   fmt.Errorf("primary model %q initialized without a provider", candidate.DisplayName),
		}
	}
	return resolvedProvider
}

// resolveAgentWorkspace determines the workspace directory for an agent.
func resolveAgentWorkspace(agentCfg *config.AgentConfig, defaults *config.AgentDefaults) string {
	if agentCfg != nil && strings.TrimSpace(agentCfg.Workspace) != "" {
		return expandHome(strings.TrimSpace(agentCfg.Workspace))
	}
	// Use the configured default workspace (respects PICOCLAW_HOME) for main.
	if agentCfg == nil || agentCfg.ID == "" ||
		routing.NormalizeAgentID(agentCfg.ID) == routing.DefaultAgentID {
		return expandHome(defaults.Workspace)
	}
	// Named agents get an isolated workspace under agents/<id>, even when they
	// are marked as the default agent.
	id := routing.NormalizeAgentID(agentCfg.ID)
	return filepath.Join(expandHome(defaults.Workspace), "..", "agents", id)
}

// SessionDirs returns the sessions folders of all configured agents.
func SessionDirs(cfg *config.Config) []string {
	dirs := []string{filepath.Join(resolveAgentWorkspace(nil, &cfg.Agents.Defaults), "sessions")}
	for i := range cfg.Agents.List {
		dirs = append(dirs, filepath.Join(resolveAgentWorkspace(&cfg.Agents.List[i], &cfg.Agents.Defaults), "sessions"))
	}
	return dirs
}

// resolveAgentModel resolves the primary model for an agent.
func resolveAgentModel(
	agentCfg *config.AgentConfig,
	defaults *config.AgentDefaults,
	definition AgentContextDefinition,
) string {
	if definition.Agent != nil && strings.TrimSpace(definition.Agent.Frontmatter.Model) != "" {
		return strings.TrimSpace(definition.Agent.Frontmatter.Model)
	}
	if agentCfg != nil && agentCfg.Model != nil && strings.TrimSpace(agentCfg.Model.Primary) != "" {
		return strings.TrimSpace(agentCfg.Model.Primary)
	}
	return defaults.GetModelName()
}

// sameWorkspacePath reports whether two workspace paths point at the same
// directory. Windows paths are compared case-insensitively.
func sameWorkspacePath(a, b string) bool {
	a = filepath.Clean(strings.TrimSpace(a))
	b = filepath.Clean(strings.TrimSpace(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// resolveAgentFallbacks resolves the fallback models for an agent.
func resolveAgentFallbacks(agentCfg *config.AgentConfig, defaults *config.AgentDefaults) []string {
	if agentCfg != nil && agentCfg.Model != nil && agentCfg.Model.Fallbacks != nil {
		return agentCfg.Model.Fallbacks
	}
	return defaults.ModelFallbacks
}

func resolveAgentSkillsFilter(
	agentCfg *config.AgentConfig,
	definition AgentContextDefinition,
) []string {
	if definition.Agent != nil && definition.Agent.Frontmatter.Skills != nil {
		return append([]string(nil), definition.Agent.Frontmatter.Skills...)
	}
	if agentCfg == nil || agentCfg.Skills == nil {
		return nil
	}
	return append([]string(nil), agentCfg.Skills...)
}

func (a *AgentInstance) AllowsMCPServer(serverName string) bool {
	if a == nil || a.MCPServerAllowlist == nil {
		return true
	}
	_, ok := a.MCPServerAllowlist[strings.ToLower(strings.TrimSpace(serverName))]
	return ok
}

// SubagentsEnabled reports whether this agent allows subagents. It only covers
// the per-agent subagents.enabled flag; the global tools.subagent switch is
// checked by the tool registration code.
func (a *AgentInstance) SubagentsEnabled() bool {
	if a == nil {
		return false
	}
	return a.Subagents.IsEnabled()
}

func compilePatterns(patterns []string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			logger.WarnCF("agent", "invalid path pattern in compilePatterns", map[string]any{
				"pattern": p,
				"error":   err.Error(),
			})
			continue
		}
		compiled = append(compiled, re)
	}
	return compiled
}

func buildAllowReadPatterns(cfg *config.Config) []*regexp.Regexp {
	var configured []string
	if cfg != nil {
		configured = cfg.Tools.AllowReadPaths
	}

	compiled := compilePatterns(configured)
	mediaDirPattern := regexp.MustCompile(mediaTempDirPattern())
	for _, pattern := range compiled {
		if pattern.String() == mediaDirPattern.String() {
			return compiled
		}
	}

	return append(compiled, mediaDirPattern)
}

func appendPathPattern(patterns []*regexp.Regexp, dir string) []*regexp.Regexp {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return patterns
	}
	sep := regexp.QuoteMeta(string(os.PathSeparator))
	pattern := "^" + regexp.QuoteMeta(filepath.Clean(dir)) + "(?:" + sep + "|$)"
	return append(patterns, compilePatterns([]string{pattern})...)
}

func mediaTempDirPattern() string {
	sep := regexp.QuoteMeta(string(os.PathSeparator))
	return "^" + regexp.QuoteMeta(filepath.Clean(media.TempDir())) + "(?:" + sep + "|$)"
}

// ModelSnapshot returns a consistent copy of the agent's LLM state without
// waiting for a pending model switch. It is safe to call while a switch is
// queued behind an in-flight turn.
func (a *AgentInstance) ModelSnapshot() agentModelSnapshot {
	if a == nil {
		return agentModelSnapshot{}
	}
	if a.modelSnapshot != nil {
		if snapshot := a.modelSnapshot.Load(); snapshot != nil {
			return *snapshot
		}
	}
	mu := a.modelStateMutex()
	mu.RLock()
	defer mu.RUnlock()
	return a.modelSnapshotLocked()
}

// storeModelSnapshotLocked publishes the current fields as an immutable
// snapshot for lock-free readers. Callers must hold the model write lock (or
// be in single-threaded construction).
func (a *AgentInstance) storeModelSnapshotLocked() {
	if a == nil || a.modelSnapshot == nil {
		return
	}
	snapshot := a.modelSnapshotLocked()
	a.modelSnapshot.Store(&snapshot)
}

// takeModel gives a copy of an agent the model that the agent has now.
func (a *AgentInstance) takeModel(snapshot agentModelSnapshot) {
	a.Provider = snapshot.Provider
	a.Model = snapshot.Model
	a.Candidates = snapshot.Candidates
	a.CandidateProviders = snapshot.CandidateProviders
	a.LightProvider = snapshot.LightProvider
	a.LightCandidates = snapshot.LightCandidates
	a.ContextWindow = snapshot.ContextWindow
	a.MaxTokens = snapshot.MaxTokens
	a.SummarizeTokenPercent = snapshot.SummarizeTokenPercent
	a.ThinkingLevel = snapshot.ThinkingLevel
	a.ThinkingLevelConfigured = snapshot.ThinkingLevelConfigured
}

func (a *AgentInstance) modelSnapshotLocked() agentModelSnapshot {
	candidateProviders := make(map[string]providers.LLMProvider, len(a.CandidateProviders))
	for key, provider := range a.CandidateProviders {
		candidateProviders[key] = provider
	}
	return agentModelSnapshot{
		Provider:                a.Provider,
		Model:                   a.Model,
		Candidates:              append([]providers.FallbackCandidate(nil), a.Candidates...),
		CandidateProviders:      candidateProviders,
		LightProvider:           a.LightProvider,
		LightCandidates:         append([]providers.FallbackCandidate(nil), a.LightCandidates...),
		ContextWindow:           a.ContextWindow,
		MaxTokens:               a.MaxTokens,
		SummarizeTokenPercent:   a.SummarizeTokenPercent,
		ThinkingLevel:           a.ThinkingLevel,
		ThinkingLevelConfigured: a.ThinkingLevelConfigured,
	}
}

// ValidateModel checks that a model alias is configured and enabled.
func (a *AgentInstance) ValidateModel(cfg *config.Config, modelName string) error {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return fmt.Errorf("model is required")
	}
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	for _, item := range cfg.ModelList {
		if item == nil || strings.TrimSpace(item.ModelName) != modelName {
			continue
		}
		if item.Disabled {
			return fmt.Errorf("model %q is disabled", modelName)
		}
		return nil
	}
	return fmt.Errorf("model %q not found in model_list or providers", modelName)
}

// SwitchModel replaces the agent's primary model in place. It takes the model
// write lock, so an in-flight turn (which holds the read lock for its whole
// lifetime) is never interrupted: the switch waits until that turn finishes.
// Subsequent turns use the new model. It does not restart the gateway or touch
// other agents.
func (a *AgentInstance) SwitchModel(cfg *config.Config, modelName string) (string, error) {
	modelName = strings.TrimSpace(modelName)
	if a == nil {
		return "", fmt.Errorf("agent is nil")
	}
	if cfg == nil {
		return "", fmt.Errorf("config is nil")
	}
	if modelName == "" {
		return "", fmt.Errorf("model is required")
	}

	mu := a.modelStateMutex()
	mu.Lock()
	defer mu.Unlock()

	var modelCfg *config.ModelConfig
	for _, item := range cfg.ModelList {
		if item != nil && strings.TrimSpace(item.ModelName) == modelName {
			modelCfg = item
			break
		}
	}
	if modelCfg == nil {
		return "", fmt.Errorf("model %q not found in model_list or providers", modelName)
	}
	if modelCfg.Disabled {
		return "", fmt.Errorf("model %q is disabled", modelName)
	}

	nextCandidates := resolveModelCandidates(cfg, cfg.Agents.Defaults.Provider, modelName, a.Fallbacks)
	if len(nextCandidates) == 0 {
		return "", fmt.Errorf("model %q did not resolve to any provider candidates", modelName)
	}
	resolvedCfg, err := resolvedCandidateModelConfig(cfg, nextCandidates[0], a.Workspace)
	if err != nil {
		return "", err
	}
	nextProvider, _, err := providers.CreateProviderFromConfig(resolvedCfg)
	if err != nil {
		return "", fmt.Errorf("failed to initialize model %q: %w", modelName, err)
	}

	nextCandidateProviders := make(map[string]providers.LLMProvider)
	copyInitializedCandidateProviders(
		a.CandidateProviders,
		nextCandidateProviders,
		a.ImageCandidates,
	)
	copyInitializedCandidateProviders(
		a.CandidateProviders,
		nextCandidateProviders,
		a.LightCandidates,
	)
	inheritPrimaryProviderForCandidates(
		cfg,
		a.Workspace,
		nextCandidates[0],
		nextCandidates[1:],
		nextProvider,
		nextCandidateProviders,
	)
	populateCandidateProvidersFromCandidates(
		cfg,
		a.Workspace,
		nextCandidates[1:],
		nextCandidateProviders,
	)

	nextMaxTokens := resolveModelMaxTokens(cfg, &cfg.Agents.Defaults, modelName)
	nextContextWindow := resolveSwitchContextWindow(cfg, &cfg.Agents.Defaults, modelName)
	nextGuess := newContextGuess(cfg, &cfg.Agents.Defaults, modelName, nextContextWindow, nextMaxTokens)
	if nextContextWindow > 0 && nextMaxTokens > nextContextWindow/2 {
		nextMaxTokens = nextContextWindow / 2
	}

	oldModel := a.Model
	oldProvider := a.Provider
	oldCandidateProviders := a.CandidateProviders
	previousProviders := make(map[string]providers.LLMProvider, len(oldCandidateProviders)+1)
	for key, provider := range oldCandidateProviders {
		previousProviders[key] = provider
	}
	previousProviders["previous-primary"] = oldProvider

	a.Model = modelName
	a.Provider = nextProvider
	a.Candidates = nextCandidates
	a.CandidateProviders = nextCandidateProviders
	a.ContextWindow = nextContextWindow
	a.MaxTokens = nextMaxTokens
	a.SummarizeTokenPercent = resolveSummarizePercent(cfg, &cfg.Agents.Defaults, modelName)
	if a.contextGuess != nil {
		a.contextGuess.Store(nextGuess)
	}
	a.ThinkingLevel = parseThinkingLevel(resolvedCfg.ThinkingLevel)
	a.ThinkingLevelConfigured = isConfiguredThinkingLevel(resolvedCfg.ThinkingLevel)
	a.storeModelSnapshotLocked()

	removed := unreferencedStatefulProviders(
		previousProviders,
		nextCandidateProviders,
		nextProvider,
		a.LightProvider,
	)
	closeUniqueStatefulProviders(removed...)
	return oldModel, nil
}

// SwitchModelSerialized serializes concurrent switch requests for the same
// agent so the last request wins deterministically. It still blocks on the
// model write lock until an in-flight turn finishes.
func (a *AgentInstance) SwitchModelSerialized(cfg *config.Config, modelName string) (string, error) {
	if a != nil && a.switchMu != nil {
		a.switchMu.Lock()
		defer a.switchMu.Unlock()
	}
	return a.SwitchModel(cfg, modelName)
}

// defaultSummarizePercent is how full the context gets before the chat is summarized.
const defaultSummarizePercent = 75

// resolveSummarizePercent returns the percentage of a model when it has one of its own, and
// otherwise the one for all models.
func resolveSummarizePercent(cfg *config.Config, defaults *config.AgentDefaults, model string) int {
	percent := 0
	if modelCfg := providers.FindModelConfigForContext(cfg, model); modelCfg != nil {
		percent = modelCfg.SummarizeTokenPercent
	}
	if percent <= 0 && defaults != nil {
		percent = defaults.SummarizeTokenPercent
	}
	if percent <= 0 {
		return defaultSummarizePercent
	}
	return min(percent, 100)
}

// resolveModelMaxTokens returns the output token limit for a model: the
// per-model override when set, otherwise the global default, falling back to a
// safe minimum when neither is configured.
func resolveModelMaxTokens(cfg *config.Config, defaults *config.AgentDefaults, model string) int {
	maxTokens := 0
	if defaults != nil {
		maxTokens = defaults.MaxTokens
	}
	if modelCfg := providers.FindModelConfigForContext(cfg, model); modelCfg != nil && modelCfg.MaxTokens > 0 {
		maxTokens = modelCfg.MaxTokens
	}
	if maxTokens == 0 {
		maxTokens = 8192
	}
	return maxTokens
}

// resolveSwitchContextWindow mirrors NewAgentInstance's context resolution so a
// runtime model switch cannot leave the agent with a stale context window.
func resolveSwitchContextWindow(
	cfg *config.Config,
	defaults *config.AgentDefaults,
	model string,
) int {
	contextWindow := defaults.ContextWindow
	if modelCfg := providers.FindModelConfigForContext(cfg, model); modelCfg != nil && modelCfg.ContextWindow > 0 {
		contextWindow = modelCfg.ContextWindow
	}
	if contextWindow == 0 {
		if modelCfg := providers.FindModelConfigForContext(cfg, model); modelCfg != nil {
			contextWindow = providers.DetectModelContextWindow(modelCfg)
		}
	}
	if contextWindow == 0 {
		contextWindow = guessContextWindow(defaults)
	}
	return contextWindow
}

// Close releases resources held by the agent's providers and session store.
func (a *AgentInstance) Close() error {
	modelMu := a.modelStateMutex()
	modelMu.Lock()
	defer modelMu.Unlock()
	providerList := make([]providers.LLMProvider, 0, 2+len(a.CandidateProviders))
	providerList = append(providerList, a.Provider, a.LightProvider)
	for _, provider := range a.CandidateProviders {
		providerList = append(providerList, provider)
	}
	closeUniqueStatefulProviders(providerList...)
	if a.Sessions != nil {
		return a.Sessions.Close()
	}
	return nil
}

func (a *AgentInstance) modelStateMutex() *sync.RWMutex {
	if a.modelMu == nil {
		return &fallbackAgentModelMu
	}
	return a.modelMu
}

func closeUniqueStatefulProviders(providerList ...providers.LLMProvider) {
	seen := make(map[string]struct{})
	for _, provider := range providerList {
		stateful, ok := provider.(providers.StatefulProvider)
		if !ok || stateful == nil {
			continue
		}
		key := fmt.Sprintf("%T:%p", stateful, stateful)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		stateful.Close()
	}
}

func copyInitializedCandidateProviders(
	source map[string]providers.LLMProvider,
	destination map[string]providers.LLMProvider,
	candidates []providers.FallbackCandidate,
) {
	for _, candidate := range candidates {
		for _, key := range []string{
			candidateProviderKey(candidate),
			providers.ModelKey(candidate.Provider, candidate.Model),
		} {
			if provider := source[key]; provider != nil {
				destination[key] = provider
			}
		}
	}
}

func unreferencedStatefulProviders(
	previous map[string]providers.LLMProvider,
	current map[string]providers.LLMProvider,
	retained ...providers.LLMProvider,
) []providers.LLMProvider {
	retainedKeys := make(map[string]struct{}, len(current)+len(retained))
	for _, provider := range current {
		retainedKeys[fmt.Sprintf("%T:%p", provider, provider)] = struct{}{}
	}
	for _, provider := range retained {
		retainedKeys[fmt.Sprintf("%T:%p", provider, provider)] = struct{}{}
	}

	removed := make([]providers.LLMProvider, 0, len(previous))
	for _, provider := range previous {
		if _, exists := retainedKeys[fmt.Sprintf("%T:%p", provider, provider)]; !exists {
			removed = append(removed, provider)
		}
	}
	return removed
}

// initSessionStore creates the session persistence backend.
// It uses the JSONL store by default and auto-migrates legacy JSON sessions.
// Falls back to SessionManager if the JSONL store cannot be initialized or
// if migration fails (which indicates the store cannot write reliably).
func initSessionStore(dir string) session.SessionStore {
	store, err := memory.NewJSONLStore(dir)
	if err != nil {
		logger.WarnCF("agent", "Memory JSONL store init failed; falling back to json sessions",
			map[string]any{"error": err.Error()})
		return session.NewSessionManager(dir)
	}

	if n, merr := memory.MigrateFromJSON(context.Background(), dir, store); merr != nil {
		// Migration failure means the store could not write data.
		// Fall back to SessionManager to avoid a split state where
		// some sessions are in JSONL and others remain in JSON.
		logger.WarnCF("agent", "Memory migration failed; falling back to json sessions",
			map[string]any{"error": merr.Error()})
		store.Close()
		return session.NewSessionManager(dir)
	} else if n > 0 {
		logger.InfoCF("agent", "Memory migrated to JSONL", map[string]any{"sessions_migrated": n})
	}

	return session.NewJSONLBackend(store)
}

func expandHome(path string) string {
	if path == "" {
		return path
	}
	if path[0] == '~' {
		home, _ := os.UserHomeDir()
		if len(path) > 1 && path[1] == '/' {
			return home + path[1:]
		}
		return home
	}
	return path
}
