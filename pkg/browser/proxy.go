package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipeed/picoclaw/pkg/utils"
)

// allowlistProxy is a local HTTP CONNECT proxy that only forwards traffic to
// hosts on the configured allowlist. Running the allowlist here, instead of
// relying on Chromium request interception, keeps the browser stable on Edge and
// still blocks redirects and sub-resource requests to other domains.
type allowlistProxy struct {
	listener net.Listener
	server   *http.Server
	url      string
	user     string
	pass     string
	domains  atomic.Pointer[[]string]
	allowAll atomic.Bool

	tempMu    sync.Mutex
	temporary map[string]time.Time

	dialer    *net.Dialer
	transport *http.Transport
	refused   refusals
}

var (
	sharedProxy     *allowlistProxy
	sharedProxyOnce sync.Once
	sharedProxyErr  error
)

func sharedAllowlistProxy() (*allowlistProxy, error) {
	sharedProxyOnce.Do(func() {
		sharedProxy, sharedProxyErr = startAllowlistProxy()
	})
	return sharedProxy, sharedProxyErr
}

func startAllowlistProxy() (*allowlistProxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to start browser allowlist proxy: %w", err)
	}

	user, err := randomToken(16)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	pass, err := randomToken(24)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}

	proxy := &allowlistProxy{
		listener:  listener,
		user:      user,
		pass:      pass,
		temporary: make(map[string]time.Time),
	}
	proxy.dialer = &net.Dialer{
		// For each address of a host; the whole request has a limit of its own.
		Timeout: 8 * time.Second,
		Control: refuseOwnPorts,
	}
	proxy.transport = &http.Transport{
		// No proxy from the environment: the address has to be checked here.
		Proxy:              nil,
		DialContext:        proxy.dial,
		DisableCompression: true,
		// Every request is checked again, also after a permission has ended.
		DisableKeepAlives: true,
	}
	proxy.url = fmt.Sprintf("http://%s:%s@%s/", user, pass, listener.Addr().String())

	empty := []string{}
	proxy.domains.Store(&empty)
	proxy.server = &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = proxy.server.Serve(listener)
	}()
	return proxy, nil
}

func (p *allowlistProxy) proxyURL() string { return p.url }

func (p *allowlistProxy) setAllowlist(domains []string, allowAll bool) {
	normalized := normalizeDomainPatterns(domains)
	p.domains.Store(&normalized)
	p.allowAll.Store(allowAll)
}

// approved reports whether the user allowed exactly this host in the dialog.
func (p *allowlistProxy) approved(host string) bool {
	if DefaultApprovals().IsAlwaysAllowed(host) {
		return true
	}
	host = canonicalHost(host)
	p.tempMu.Lock()
	defer p.tempMu.Unlock()
	expires, ok := p.temporary[host]
	if ok && time.Now().After(expires) {
		delete(p.temporary, host)
		return false
	}
	return ok
}

func (p *allowlistProxy) hostAllowed(host string) bool {
	if p.approved(host) {
		return true
	}
	patterns := *p.domains.Load()
	if HostScope(host) != ScopePublic {
		return hostListed(host, patterns)
	}
	return p.allowAll.Load() || HostAllowed(host, patterns)
}

// dial connects to a host that passed hostAllowed. The address is checked after the
// name was resolved, so a public name cannot lead into the local network. A local
// address was allowed by the user by its own name.
func (p *allowlistProxy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	local := HostScope(host) != ScopePublic && p.hostAllowed(host)
	return utils.NewSafeDialContext(p.dialer, nil, func() bool { return local })(ctx, network, address)
}

// refuse answers a request for a host that is not allowed.
func (p *allowlistProxy) refuse(w http.ResponseWriter, host string) {
	reason := "domain is not in the browser allowlist: " + host
	if HostScope(host) != ScopePublic {
		reason = LocalRefusal(host)
	}
	p.refused.add(host, reason)
	http.Error(w, reason, http.StatusForbidden)
}

// dialFailed answers a request whose connection failed.
func (p *allowlistProxy) dialFailed(w http.ResponseWriter, host string, err error) {
	switch {
	case errors.Is(err, utils.ErrPrivateAddress):
		reason := leadsIntoLocalNetwork(host)
		p.refused.add(host, reason)
		http.Error(w, reason, http.StatusForbidden)
	case errors.Is(err, errOwnPort):
		reason := host + ": " + errOwnPort.Error()
		p.refused.add(host, reason)
		http.Error(w, reason, http.StatusForbidden)
	default:
		http.Error(w, "failed to connect to "+host, http.StatusBadGateway)
	}
}

func (p *allowlistProxy) allowTemporarily(host string, ttl time.Duration) {
	host = canonicalHost(host)
	if host == "" {
		return
	}
	p.tempMu.Lock()
	p.temporary[host] = time.Now().Add(ttl)
	p.tempMu.Unlock()
}

func allowProxyHostTemporarily(host string, ttl time.Duration) {
	if sharedProxy != nil {
		sharedProxy.allowTemporarily(host, ttl)
	}
}

func allowProxyHostForever(host string) {
	if sharedProxy != nil {
		sharedProxy.allowTemporarily(host, 100*365*24*time.Hour)
	}
}

func (p *allowlistProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.authorized(r) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="picoclaw-browser"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}

	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTP(w, r)
}

func (p *allowlistProxy) authorized(r *http.Request) bool {
	header := r.Header.Get("Proxy-Authorization")
	const prefix = "Basic "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return false
	}
	expected := p.user + ":" + p.pass
	return subtle.ConstantTimeCompare(decoded, []byte(expected)) == 1
}

func (p *allowlistProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
		port = "443"
	}
	if !p.hostAllowed(host) {
		p.refuse(w, host)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	target, err := p.dial(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		p.dialFailed(w, host, err)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = target.Close()
		http.Error(w, "proxy hijacking is not supported", http.StatusInternalServerError)
		return
	}
	client, _, err := hijacker.Hijack()
	if err != nil {
		_ = target.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	go func() {
		_, _ = io.Copy(target, client)
		_ = target.Close()
	}()
	go func() {
		_, _ = io.Copy(client, target)
		_ = client.Close()
	}()
}

func (p *allowlistProxy) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || r.URL.Hostname() == "" {
		http.Error(w, "invalid proxy request", http.StatusBadRequest)
		return
	}
	host := r.URL.Hostname()
	if !p.hostAllowed(host) {
		p.refuse(w, host)
		return
	}

	outbound := r.Clone(r.Context())
	outbound.RequestURI = ""
	outbound.URL.Scheme = "http"
	outbound.URL.Host = r.URL.Host
	outbound.Header.Del("Proxy-Authorization")
	outbound.Header.Del("Proxy-Connection")
	outbound.Host = r.URL.Host

	client := &http.Client{
		Transport: p.transport,
		Timeout:   60 * time.Second,
		// The browser follows redirects itself. Otherwise the page of the second host
		// would belong to the first one, whose scripts could read it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(outbound)
	if err != nil {
		p.dialFailed(w, host, err)
		return
	}
	defer resp.Body.Close()

	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func randomToken(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate proxy credentials: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
