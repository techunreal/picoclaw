package api

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/browser"
	"github.com/sipeed/picoclaw/pkg/config"
	ppid "github.com/sipeed/picoclaw/pkg/pid"
)

// callGateway sends a request to the internal API of the running gateway.
func (h *Handler) callGateway(method, path string, body []byte) ([]byte, int, error) {
	if !h.gatewayAvailableForProxy() {
		return nil, http.StatusServiceUnavailable, errGatewayNotRunning
	}
	pidData := ppid.ReadPidFileWithCheck(globalConfigDir())
	if pidData == nil || strings.TrimSpace(pidData.Token) == "" {
		return nil, http.StatusServiceUnavailable, errGatewayTokenMissing
	}

	target := h.gatewayProxyURL()
	reference, err := url.Parse(path)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	target = target.ResolveReference(reference)
	req, err := http.NewRequest(method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	req.Header.Set("Authorization", "Bearer "+pidData.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return responseBody, resp.StatusCode, nil
}

func (h *Handler) persistBrowserDomain(domain string) error {
	domain = browser.NormalizeDomainPattern(domain)
	if domain == "" {
		return nil
	}

	h.configMu.Lock()
	defer h.configMu.Unlock()

	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		return err
	}
	for _, existing := range cfg.Tools.Browser.AllowedDomains {
		if browser.NormalizeDomainPattern(existing) == domain {
			return nil
		}
	}
	cfg.Tools.Browser.AllowedDomains = append(cfg.Tools.Browser.AllowedDomains, domain)
	return config.SaveConfig(h.configPath, cfg)
}

func writeRawBrowserSettingsJSON(w http.ResponseWriter, status int, body []byte) {
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

var (
	errGatewayNotRunning   = &gatewayUnavailableError{"The gateway is not running."}
	errGatewayTokenMissing = &gatewayUnavailableError{"The gateway session token is unavailable."}
)

type gatewayUnavailableError struct{ message string }

func (e *gatewayUnavailableError) Error() string { return e.message }
