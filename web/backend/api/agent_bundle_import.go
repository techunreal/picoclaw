package api

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/skills"
)

// commandTools can run shell commands. cron only does so for an agent that also has
// exec, but it keeps working after the chat has ended, so it needs a tick too.
var commandTools = []string{"cron", "exec"}

// agentBundlePreview shows what a bundle asks for before anything is saved.
type agentBundlePreview struct {
	// SHA256 has to come back with the import, so that only the file the user has
	// seen can be imported.
	SHA256  string `json:"sha256"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Renamed bool   `json:"renamed"`
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`

	Model       string `json:"model"`
	ModelSource string `json:"model_source"`
	// MissingModels are not configured here and are left out of the settings.
	MissingModels []string `json:"missing_models"`
	// UnknownFileModel is set when AGENT.md names a model that is not configured
	// here. The file is not changed for it.
	UnknownFileModel string `json:"unknown_file_model,omitempty"`

	// AllTools means that nothing in the bundle limits the tools.
	AllTools     bool     `json:"all_tools"`
	Tools        []string `json:"tools"`
	CommandTools []string `json:"command_tools"`
	DefaultTools []string `json:"default_tools"`

	AllSkills     bool     `json:"all_skills"`
	Skills        []string `json:"skills"`
	BundledSkills []string `json:"bundled_skills"`
	// DroppedSkills would replace the locked skill and are not imported.
	DroppedSkills []string `json:"dropped_skills"`

	SubagentsEnabled   bool                `json:"subagents_enabled"`
	AllowAgents        []bundleAgentTarget `json:"allow_agents"`
	DefaultAllowAgents []string            `json:"default_allow_agents"`

	AllMCPServers bool     `json:"all_mcp_servers"`
	MCPServers    []string `json:"mcp_servers"`
}

// bundleAgentTarget is an agent that the bundle wants to hand work to. The ID comes
// from another installation, so the name of the local agent behind it is shown.
type bundleAgentTarget struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Exists       bool   `json:"exists"`
	All          bool   `json:"all,omitempty"`
	Main         bool   `json:"main,omitempty"`
	RunsCommands bool   `json:"runs_commands,omitempty"`
}

// agentBundleOptions is what the user chose in the preview. A nil list means the
// default of the preview.
type agentBundleOptions struct {
	Confirm     string    `json:"confirm"`
	AllTools    bool      `json:"all_tools"`
	Tools       *[]string `json:"tools"`
	AllowAgents *[]string `json:"allow_agents"`
}

type agentBundleError struct {
	status        int
	code, message string
}

func (e *agentBundleError) Error() string { return e.message }

func bundleErrorf(status int, code, format string, args ...any) error {
	return &agentBundleError{status: status, code: code, message: fmt.Sprintf(format, args...)}
}

func writeAgentBundleError(w http.ResponseWriter, err error) {
	var known *agentBundleError
	if !errors.As(err, &known) {
		known = &agentBundleError{http.StatusInternalServerError, "bundle_import_failed", err.Error()}
	}
	writeAgentsAPIError(w, known.status, known.code, known.message)
}

// agentBundleUpload is a checked bundle in a temporary file.
type agentBundleUpload struct {
	reader   *zip.ReadCloser
	path     string
	sha256   string
	manifest agentBundleManifest
	agent    config.AgentConfig
	options  string
}

func (u *agentBundleUpload) Close() {
	_ = u.reader.Close()
	_ = os.Remove(u.path)
}

func readAgentBundleUpload(w http.ResponseWriter, r *http.Request) (*agentBundleUpload, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAgentBundleZipBytes+10<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return nil, bundleErrorf(uploadErrorStatus(err), "invalid_bundle", "Expected a ZIP upload: %v", err)
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		file, _, err = r.FormFile("zip")
	}
	if err != nil {
		return nil, bundleErrorf(http.StatusBadRequest, "invalid_bundle", "Upload a ZIP file in the 'file' field.")
	}
	defer file.Close()

	tmp, err := os.CreateTemp("", "picoclaw-agent-import-*.zip")
	if err != nil {
		return nil, bundleErrorf(http.StatusInternalServerError, "bundle_create_failed", "%v", err)
	}
	upload := &agentBundleUpload{path: tmp.Name(), options: r.FormValue("options")}
	ok := false
	defer func() {
		if ok {
			return
		}
		if upload.reader != nil {
			_ = upload.reader.Close()
		}
		_ = os.Remove(upload.path)
	}()

	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(file, maxAgentBundleZipBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		return nil, bundleErrorf(http.StatusBadRequest, "invalid_bundle", "%v", copyErr)
	}
	if closeErr != nil {
		return nil, bundleErrorf(http.StatusInternalServerError, "bundle_read_failed", "%v", closeErr)
	}
	if written > maxAgentBundleZipBytes {
		return nil, bundleErrorf(http.StatusRequestEntityTooLarge, "bundle_too_large", "The ZIP is too large.")
	}
	upload.sha256 = hex.EncodeToString(hash.Sum(nil))

	upload.reader, err = zip.OpenReader(upload.path)
	if err != nil {
		return nil, bundleErrorf(http.StatusBadRequest, "invalid_bundle", "Invalid ZIP: %v", err)
	}
	if err := upload.readSettings(); err != nil {
		return nil, err
	}
	ok = true
	return upload, nil
}

func (u *agentBundleUpload) readSettings() error {
	if len(u.reader.File) > maxAgentBundleEntries {
		return bundleErrorf(http.StatusRequestEntityTooLarge, "bundle_too_large", "The ZIP has too many entries.")
	}
	var declaredTotal uint64
	for _, entry := range u.reader.File {
		if entry.UncompressedSize64 > maxAgentBundleFileBytes {
			return bundleErrorf(http.StatusRequestEntityTooLarge, "bundle_too_large", "%s is too large.", entry.Name)
		}
		declaredTotal += entry.UncompressedSize64
	}
	if declaredTotal > maxAgentBundleTotal {
		return bundleErrorf(http.StatusRequestEntityTooLarge, "bundle_too_large",
			"The extracted bundle would be too large.")
	}

	hasManifest, hasAgent := false, false
	for _, entry := range u.reader.File {
		switch entry.Name {
		case "manifest.json":
			if err := decodeZipJSON(entry, &u.manifest); err != nil {
				return bundleErrorf(http.StatusBadRequest, "invalid_bundle", "manifest.json: %v", err)
			}
			hasManifest = true
		case "agent.json":
			if err := decodeZipJSON(entry, &u.agent); err != nil {
				return bundleErrorf(http.StatusBadRequest, "invalid_bundle", "agent.json: %v", err)
			}
			hasAgent = true
		}
	}
	if !hasManifest || !hasAgent {
		return bundleErrorf(http.StatusBadRequest, "invalid_bundle",
			"The bundle must contain manifest.json and agent.json.")
	}
	if u.manifest.Format != agentBundleFormat || u.manifest.FormatVersion != agentBundleFormatVer {
		return bundleErrorf(http.StatusBadRequest, "unsupported_bundle", "Unsupported agent bundle format.")
	}
	return nil
}

func (h *Handler) handleInspectAgentBundle(w http.ResponseWriter, r *http.Request) {
	upload, err := readAgentBundleUpload(w, r)
	if err != nil {
		writeAgentBundleError(w, err)
		return
	}
	defer upload.Close()
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAgentsAPIError(w, http.StatusInternalServerError, "config_load_failed", err.Error())
		return
	}

	// The preview unpacks like the import does, but into a temporary folder. Reading
	// the names in the ZIP instead could give another answer than the file system.
	staging, err := os.MkdirTemp("", "picoclaw-agent-inspect-*")
	if err != nil {
		writeAgentsAPIError(w, http.StatusInternalServerError, "bundle_create_failed", err.Error())
		return
	}
	defer os.RemoveAll(staging)
	preview, _, err := planAgentBundle(cfg, upload, staging)
	if err != nil {
		writeAgentBundleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h *Handler) handleImportAgentBundle(w http.ResponseWriter, r *http.Request) {
	upload, err := readAgentBundleUpload(w, r)
	if err != nil {
		writeAgentBundleError(w, err)
		return
	}
	defer upload.Close()

	var options agentBundleOptions
	if raw := strings.TrimSpace(upload.options); raw != "" {
		if err := json.Unmarshal([]byte(raw), &options); err != nil {
			writeAgentsAPIError(w, http.StatusBadRequest, "invalid_options", "The import options are not valid JSON.")
			return
		}
	}
	if options.Confirm == "" {
		writeAgentsAPIError(w, http.StatusConflict, "confirmation_required",
			"Review what the agent bundle asks for before you import it.")
		return
	}
	if !strings.EqualFold(options.Confirm, upload.sha256) {
		writeAgentsAPIError(w, http.StatusConflict, "bundle_changed",
			"This is not the file that was reviewed. Choose it again.")
		return
	}

	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		writeAgentsAPIError(w, http.StatusInternalServerError, "config_load_failed", err.Error())
		return
	}
	preview, err := h.importAgentBundle(cfg, upload, options)
	if err != nil {
		writeAgentBundleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"agent":            preview.ID,
		"name":             preview.Name,
		"renamed":          preview.Renamed,
		"restart_required": true,
	})
}

// importAgentBundle saves a confirmed bundle. The caller holds configMu.
func (h *Handler) importAgentBundle(
	cfg *config.Config, upload *agentBundleUpload, options agentBundleOptions,
) (*agentBundlePreview, error) {
	if len(cfg.Agents.List) >= maxAgents {
		return nil, bundleErrorf(http.StatusBadRequest, "too_many_agents", "The agent limit has been reached.")
	}
	agentsRoot := agentBundleRoot(cfg)
	if err := os.MkdirAll(agentsRoot, 0o755); err != nil {
		return nil, bundleErrorf(http.StatusInternalServerError, "workspace_create_failed", "%v", err)
	}
	workspace, err := os.MkdirTemp(agentsRoot, ".import-")
	if err != nil {
		return nil, bundleErrorf(http.StatusInternalServerError, "workspace_create_failed", "%v", err)
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(workspace)
		}
	}()

	preview, incoming, err := planAgentBundle(cfg, upload, workspace)
	if err != nil {
		return nil, err
	}
	if err := applyBundleTools(workspace, preview, options); err != nil {
		return nil, err
	}
	if err := applyBundleTargets(&incoming, preview, options); err != nil {
		return nil, err
	}
	incoming, err = validateBundleAgent(cfg, incoming)
	if err != nil {
		return nil, err
	}

	finalWorkspace := filepath.Join(agentsRoot, preview.ID)
	if err := os.Rename(workspace, finalWorkspace); err != nil {
		return nil, bundleErrorf(http.StatusInternalServerError, "workspace_create_failed", "%v", err)
	}
	workspace = finalWorkspace
	cfg.Agents.List = append(cfg.Agents.List, incoming)
	if err := config.SaveConfig(h.configPath, cfg); err != nil {
		return nil, bundleErrorf(http.StatusInternalServerError, "config_save_failed", "%v", err)
	}
	done = true
	return preview, nil
}

func agentBundleRoot(cfg *config.Config) string {
	return filepath.Dir(derivedAgentWorkspace(cfg, "probe"))
}

// planAgentBundle unpacks the workspace into staging and works out what an import
// would do. The settings it returns hold only what is available here.
func planAgentBundle(
	cfg *config.Config, upload *agentBundleUpload, staging string,
) (*agentBundlePreview, config.AgentConfig, error) {
	incoming := upload.agent
	files, size, err := extractBundleWorkspace(upload.reader.File, staging)
	if err != nil {
		return nil, incoming, bundleErrorf(http.StatusBadRequest, "invalid_bundle", "%v", err)
	}
	if files == 0 {
		return nil, incoming, bundleErrorf(http.StatusBadRequest, "empty_bundle", "The bundle has no workspace files.")
	}
	preview := &agentBundlePreview{SHA256: upload.sha256, Files: files, Bytes: size}

	originalID := strings.TrimSpace(incoming.ID)
	if originalID == "" {
		originalID = strings.TrimSpace(upload.manifest.AgentID)
	}
	preview.ID, err = uniqueBundleAgentID(cfg, agentBundleRoot(cfg), normalizeBundleAgentID(originalID, incoming.Name))
	if err != nil {
		return nil, incoming, bundleErrorf(http.StatusInternalServerError, "agent_id_unavailable", "%v", err)
	}
	preview.Renamed = !strings.EqualFold(originalID, preview.ID)
	incoming.ID = preview.ID
	incoming.Workspace = ""
	incoming.Default = false
	incoming.Name = bundleAgentName(incoming.Name, preview.ID, preview.Renamed)
	preview.Name = incoming.Name

	planBundleModel(cfg, staging, &incoming, preview)
	planBundleTools(staging, preview)
	if err := planBundleSkills(staging, incoming, preview); err != nil {
		return nil, incoming, err
	}
	planBundleTargets(cfg, incoming, preview)

	servers, limited := agent.AgentDefinitionMCPServers(staging)
	preview.AllMCPServers = !limited
	preview.MCPServers = append([]string{}, servers...)
	return preview, incoming, nil
}

func bundleAgentName(name, id string, renamed bool) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return id
	}
	if !renamed {
		return name
	}
	const suffix = " (imported)"
	// Shorten a long name for the suffix; a name that is too long by itself is an error.
	if limit := maxAgentNameLen - len(suffix); len(name) > limit && len(name) <= maxAgentNameLen {
		for !utf8.RuneStart(name[limit]) {
			limit--
		}
		name = strings.TrimSpace(name[:limit])
	}
	return name + suffix
}

// planBundleModel removes models that are not configured here. The default model
// is used instead of a missing one.
func planBundleModel(
	cfg *config.Config, staging string, incoming *config.AgentConfig, preview *agentBundlePreview,
) {
	known := map[string]bool{}
	for _, model := range cfg.ModelList {
		if model != nil {
			known[strings.TrimSpace(model.ModelName)] = true
		}
	}
	preview.MissingModels = []string{}
	available := func(name string) bool {
		name = strings.TrimSpace(name)
		if known[name] {
			return true
		}
		if name != "" && !slices.Contains(preview.MissingModels, name) {
			preview.MissingModels = append(preview.MissingModels, name)
		}
		return false
	}
	keep := func(model *config.AgentModelConfig) *config.AgentModelConfig {
		if model == nil {
			return nil
		}
		kept := &config.AgentModelConfig{Primary: strings.TrimSpace(model.Primary)}
		hasPrimary := available(model.Primary)
		for _, name := range model.Fallbacks {
			if available(name) {
				kept.Fallbacks = append(kept.Fallbacks, name)
			}
		}
		if !hasPrimary {
			return nil
		}
		return kept
	}
	incoming.Model = keep(incoming.Model)
	if incoming.Subagents != nil {
		subagents := *incoming.Subagents
		subagents.Model = keep(subagents.Model)
		incoming.Subagents = &subagents
	}

	switch fileModel := agent.AgentDefinitionModel(staging); {
	case fileModel != "":
		preview.Model, preview.ModelSource = fileModel, "frontmatter"
		if !known[fileModel] {
			preview.UnknownFileModel = fileModel
		}
	case incoming.Model != nil:
		preview.Model, preview.ModelSource = incoming.Model.Primary, "override"
	default:
		preview.Model, preview.ModelSource = cfg.Agents.Defaults.GetModelName(), "global"
	}
}

func planBundleTools(staging string, preview *agentBundlePreview) {
	allowed, limited := agent.AgentDefinitionTools(staging)
	preview.AllTools = !limited
	preview.Tools = append([]string{}, allowed...)
	preview.CommandTools = []string{}
	if !limited {
		preview.CommandTools = append(preview.CommandTools, commandTools...)
		preview.DefaultTools = slices.Sorted(slices.Values(defaultProfileTools))
		return
	}
	preview.DefaultTools = []string{}
	for _, name := range allowed {
		if slices.Contains(commandTools, name) {
			preview.CommandTools = append(preview.CommandTools, name)
		} else {
			preview.DefaultTools = append(preview.DefaultTools, name)
		}
	}
}

// planBundleSkills lists the skills and removes copies of the locked skill. The
// runtime prefers skills of the workspace, so such a copy would replace it.
func planBundleSkills(staging string, incoming config.AgentConfig, preview *agentBundlePreview) error {
	preview.Skills = append([]string{}, incoming.Skills...)
	preview.AllSkills = incoming.Skills == nil
	if declared, ok := agent.AgentDefinitionSkills(staging); ok {
		preview.Skills, preview.AllSkills = append([]string{}, declared...), false
	}

	names := map[string]string{} // folder -> skill name
	for _, skill := range skills.NewSkillsLoader(staging, "", "").ListSkills() {
		names[skill.Directory] = skill.Name
	}
	preview.BundledSkills, preview.DroppedSkills = []string{}, []string{}
	root := filepath.Join(staging, "skills")
	folders, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return bundleErrorf(http.StatusBadRequest, "invalid_bundle", "skills: %v", err)
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		if strings.EqualFold(folder.Name(), lockedAgentSkill) || strings.EqualFold(names[folder.Name()], lockedAgentSkill) {
			if err := os.RemoveAll(filepath.Join(root, folder.Name())); err != nil {
				return err
			}
			preview.DroppedSkills = append(preview.DroppedSkills, folder.Name())
			continue
		}
		preview.BundledSkills = append(preview.BundledSkills, folder.Name())
	}
	return nil
}

func planBundleTargets(cfg *config.Config, incoming config.AgentConfig, preview *agentBundlePreview) {
	preview.SubagentsEnabled = incoming.Subagents.IsEnabled()
	preview.AllowAgents, preview.DefaultAllowAgents = []bundleAgentTarget{}, []string{}
	if incoming.Subagents == nil {
		return
	}
	for _, id := range normalizeStringList(incoming.Subagents.AllowAgents, maxAgents) {
		target := bundleAgentTarget{ID: id}
		if id == "*" {
			target.All, target.Exists, target.RunsCommands = true, true, true
			preview.AllowAgents = append(preview.AllowAgents, target)
			continue
		}
		// Compare like the runtime does: "MAIN" and even "!" mean main there.
		normalized := routing.NormalizeAgentID(id)
		target.Main = normalized == routing.DefaultAgentID
		for _, local := range runtimeAgents(cfg) {
			if routing.NormalizeAgentID(local.ID) != normalized {
				continue
			}
			target.Exists = true
			target.Name = strings.TrimSpace(local.Name)
			if target.Name == "" {
				target.Name = local.ID
			}
			workspace, _ := effectiveAgentWorkspace(cfg, local)
			target.RunsCommands = agentRunsCommands(workspace)
			break
		}
		preview.AllowAgents = append(preview.AllowAgents, target)
		// Such an agent runs commands with its own tools for whoever asks it to.
		if target.Exists && !target.Main && !target.RunsCommands {
			preview.DefaultAllowAgents = append(preview.DefaultAllowAgents, id)
		}
	}
}

// runtimeAgents lists the agents that the gateway creates. It adds main when the
// config does not name it.
func runtimeAgents(cfg *config.Config) []config.AgentConfig {
	for _, listed := range cfg.Agents.List {
		if routing.NormalizeAgentID(listed.ID) == routing.DefaultAgentID {
			return cfg.Agents.List
		}
	}
	return append(slices.Clone(cfg.Agents.List), config.AgentConfig{ID: routing.DefaultAgentID, Name: "Pico"})
}

// agentRunsCommands reports whether the agent of a workspace may use a tool that
// runs shell commands.
func agentRunsCommands(workspace string) bool {
	allowed, limited := agent.AgentDefinitionTools(workspace)
	return !limited || slices.ContainsFunc(commandTools, func(name string) bool {
		return slices.Contains(allowed, name)
	})
}

// applyBundleTools writes the chosen tools into AGENT.md. When the choice is what
// the bundle already says, the file is not touched.
func applyBundleTools(workspace string, preview *agentBundlePreview, options agentBundleOptions) error {
	if options.AllTools {
		if !preview.AllTools {
			return bundleErrorf(http.StatusBadRequest, "invalid_tools", "The bundle does not ask for all tools.")
		}
		return nil
	}
	chosen := preview.DefaultTools
	if options.Tools != nil {
		chosen = []string{}
		for _, name := range normalizeStringList(*options.Tools, 0) {
			name = strings.ToLower(name)
			if !preview.AllTools && !slices.Contains(preview.Tools, name) {
				return bundleErrorf(http.StatusBadRequest, "invalid_tools", "The bundle does not ask for the tool %q.", name)
			}
			chosen = append(chosen, name)
		}
	}
	return setWorkspaceTools(workspace, chosen)
}

// setWorkspaceTools limits the agent of a workspace to the given tools. It reads the
// result back with the runtime rules, because a file that the runtime understands
// differently could allow every tool.
func setWorkspaceTools(workspace string, chosen []string) error {
	want := slices.Compact(slices.Sorted(slices.Values(chosen)))
	matches := func() bool {
		allowed, limited := agent.AgentDefinitionTools(workspace)
		return limited && slices.Equal(allowed, want)
	}
	if matches() {
		return nil
	}

	target := filepath.Join(workspace, string(agent.AgentDefinitionSourceAgent))
	content, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		// The runtime reads AGENTS.md only when there is no AGENT.md.
		content, err = os.ReadFile(filepath.Join(workspace, string(agent.AgentDefinitionSourceAgents)))
		if errors.Is(err, fs.ErrNotExist) {
			content, err = nil, nil
		}
	}
	if err != nil {
		return bundleErrorf(http.StatusBadRequest, "invalid_tools", "Could not read AGENT.md: %v", err)
	}
	updated, err := agent.SetDefinitionTools(string(content), want)
	if err != nil {
		return bundleErrorf(http.StatusBadRequest, "invalid_tools", "Could not set the tools: %v", err)
	}
	if err := writeFileAtomic(target, []byte(updated), 0o644); err != nil {
		return bundleErrorf(http.StatusInternalServerError, "workspace_create_failed", "%v", err)
	}
	if !matches() {
		return bundleErrorf(http.StatusBadRequest, "invalid_tools", "Could not limit the tools in AGENT.md.")
	}
	return nil
}

func applyBundleTargets(
	incoming *config.AgentConfig, preview *agentBundlePreview, options agentBundleOptions,
) error {
	chosen := preview.DefaultAllowAgents
	if options.AllowAgents != nil {
		chosen = normalizeStringList(*options.AllowAgents, 0)
		for _, id := range chosen {
			if !slices.ContainsFunc(preview.AllowAgents, func(target bundleAgentTarget) bool {
				return target.ID == id && target.Exists
			}) {
				return bundleErrorf(http.StatusBadRequest, "invalid_allow_agents",
					"The agent %q was not offered in the preview.", id)
			}
		}
	}
	if incoming.Subagents != nil {
		subagents := *incoming.Subagents
		subagents.AllowAgents = chosen
		incoming.Subagents = &subagents
	}
	return nil
}

// validateBundleAgent checks the new agent like every other way to save one. Only
// new problems count: a mistake that is already in the config must not block an
// import, and the agents that are already there are not changed.
func validateBundleAgent(cfg *config.Config, incoming config.AgentConfig) (config.AgentConfig, error) {
	existing := append([]config.AgentConfig(nil), cfg.Agents.List...)
	_, before := validateAgentsConfig(cfg, existing, nil)
	normalized, after := validateAgentsConfig(cfg, append(existing, incoming), nil)
	problems := slices.DeleteFunc(after, func(problem string) bool { return slices.Contains(before, problem) })
	if len(problems) > 0 {
		return incoming, bundleErrorf(http.StatusBadRequest, "invalid_agents", "%s", strings.Join(problems, "; "))
	}
	for _, candidate := range normalized {
		if candidate.ID == incoming.ID {
			return candidate, nil
		}
	}
	return incoming, bundleErrorf(http.StatusBadRequest, "invalid_agents", "The imported agent was not found.")
}
