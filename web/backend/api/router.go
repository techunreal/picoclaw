package api

import (
	"net/http"
	"strings"
	"sync"

	"github.com/sipeed/picoclaw/pkg/audio/tts/local"
	"github.com/sipeed/picoclaw/web/backend/launcherconfig"
)

// Handler serves HTTP API requests.
type Handler struct {
	configPath                 string
	serverPort                 int
	serverPublic               bool
	serverPublicExplicit       bool
	serverHostInput            string
	serverHostExplicit         bool
	serverCIDRs                []string
	serverAllowLocalhostBypass bool
	serverTrustedProxyCIDRs    []string
	debug                      bool
	// Serializes model-related config writes. Other config endpoints still
	// coordinate their own load-modify-save cycles.
	configMu    sync.Mutex
	oauthMu     sync.Mutex
	oauthFlows  map[string]*oauthFlow
	oauthState  map[string]string
	weixinMu    sync.Mutex
	weixinFlows map[string]*weixinFlow
	wecomMu     sync.Mutex
	wecomFlows  map[string]*wecomFlow
	// Serializes agent file writes so revision checks and backups cannot
	// interleave between concurrent editors.
	agentFilesMu sync.Mutex
	// Serializes backup export/inspect/restore operations and guards the
	// short-lived upload map used by the two-step restore flow.
	backupMu      sync.Mutex
	backupUploads map[string]*backupUpload
	restart       *launcherRestart
}

// NewHandler creates an instance of the API handler.
func NewHandler(configPath string) *Handler {
	return &Handler{
		configPath:                 configPath,
		serverPort:                 launcherconfig.DefaultPort,
		serverAllowLocalhostBypass: launcherconfig.Default().AllowLocalhostBypass,
		oauthFlows:                 make(map[string]*oauthFlow),
		oauthState:                 make(map[string]string),
		weixinFlows:                make(map[string]*weixinFlow),
		wecomFlows:                 make(map[string]*wecomFlow),
		backupUploads:              make(map[string]*backupUpload),
		restart:                    newLauncherRestart(),
	}
}

// SetServerOptions stores current backend listen options for fallback behavior.
func (h *Handler) SetServerOptions(port int, public bool, publicExplicit bool, allowedCIDRs []string) {
	h.serverPort = port
	h.serverPublic = public
	h.serverPublicExplicit = publicExplicit
	h.serverHostInput = ""
	h.serverHostExplicit = false
	h.serverCIDRs = append([]string(nil), allowedCIDRs...)
}

func (h *Handler) SetServerAccessOptions(allowLocalhostBypass bool, trustedProxyCIDRs []string) {
	h.serverAllowLocalhostBypass = allowLocalhostBypass
	h.serverTrustedProxyCIDRs = append([]string(nil), trustedProxyCIDRs...)
}

// SetServerBindHost stores the launcher's effective bind host.
// When explicit is true, hostInput is the normalized -host / PICOCLAW_LAUNCHER_HOST value.
func (h *Handler) SetServerBindHost(hostInput string, explicit bool) {
	h.serverHostInput = strings.TrimSpace(hostInput)
	if !explicit {
		h.serverHostInput = ""
	}
	h.serverHostExplicit = explicit
}

func (h *Handler) SetDebug(debug bool) {
	h.debug = debug
}

// RegisterRoutes binds all API endpoint handlers to the ServeMux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	// Config CRUD
	h.registerConfigRoutes(mux)

	// Pico Channel (WebSocket chat)
	h.registerPicoRoutes(mux)

	// Gateway process lifecycle
	h.registerGatewayRoutes(mux)

	// Session history
	h.registerSessionRoutes(mux)

	// Chat attachments (PDF/text/audio extraction for the composer)
	h.registerChatAttachmentRoutes(mux)

	// Scheduled task (cron) management proxy
	h.registerCronRoutes(mux)

	// Subagent monitor proxy
	h.registerSubagentRoutes(mux)
	h.registerPermissionRoutes(mux)

	// Runtime token usage proxy
	h.registerUsageRoutes(mux)

	// Backup export / inspect / restore
	h.registerBackupRoutes(mux)

	// OAuth login and credential management
	h.registerOAuthRoutes(mux)

	// Model list management
	h.registerModelRoutes(mux)

	// Channel catalog (for frontend navigation/config pages)
	h.registerChannelRoutes(mux)

	// Skills and tools support/actions
	h.registerSkillRoutes(mux)
	h.registerToolRoutes(mux)

	// Agent memory/definition files
	h.registerAgentFileRoutes(mux)

	// Multi-agent configuration (list + dispatch)
	h.registerAgentRoutes(mux)

	// Memory prompt master switch
	h.registerAgentMemoryRoutes(mux)

	// OS startup / launch-at-login
	h.registerStartupRoutes(mux)

	// Launcher service parameters (port/public)
	h.registerLauncherConfigRoutes(mux)
	h.registerFirewallRoutes(mux)

	// Self-update endpoint (requires dashboard auth)
	h.registerUpdateRoutes(mux)

	// Runtime build/version metadata
	h.registerVersionRoutes(mux)

	// WeChat QR login flow
	h.registerWeixinRoutes(mux)

	// WeCom QR login flow
	h.registerWecomRoutes(mux)
}

// Shutdown gracefully shuts down the handler, stopping the gateway if it was started by this handler
// and the local voices that no other PicoClaw process uses.
func (h *Handler) Shutdown() {
	h.StopGateway()
	local.StopAll()
}
