package browser

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sipeed/picoclaw/pkg/utils"
)

// LocalScope tells where an address leads that is not a public website.
type LocalScope string

const (
	ScopePublic   LocalScope = ""
	ScopeComputer LocalScope = "computer" // the computer on which PicoClaw runs
	ScopeNetwork  LocalScope = "network"  // a device in the home network
)

// localSuffixes are endings of names that the public DNS does not have, so nobody
// outside can point them at a device in the home network.
var localSuffixes = []string{".local", ".lan", ".home.arpa", ".home", ".internal", ".localdomain"}

// HostScope classifies an address as the user wrote it. Local are private IP
// addresses, names without a dot, and names that end like localSuffixes. Every other
// name is public, wherever it leads: its owner can change that at any time.
func HostScope(host string) LocalScope {
	host = canonicalHost(host)
	if ip := net.ParseIP(host); ip != nil {
		switch {
		case ip.IsLoopback() || ip.IsUnspecified():
			return ScopeComputer
		case utils.IsPrivateOrRestrictedIP(ip):
			return ScopeNetwork
		}
		return ScopePublic
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ScopeComputer
	}
	if host != "" && !strings.Contains(host, ".") {
		return ScopeNetwork
	}
	for _, suffix := range localSuffixes {
		if strings.HasSuffix(host, suffix) {
			return ScopeNetwork
		}
	}
	return ScopePublic
}

// canonicalHost gives every spelling of an IP address the same text.
func canonicalHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return ip.String()
	}
	return host
}

// hostListed is HostAllowed for one local address: only its own entry counts.
// Permission for all sites or for *.example is not meant for devices at home.
func hostListed(host string, patterns []string) bool {
	host = canonicalHost(host)
	for _, pattern := range patterns {
		if host != "" && canonicalHost(NormalizeDomainPattern(pattern)) == host {
			return true
		}
	}
	return false
}

var (
	errOwnPort = errors.New("this is PicoClaw itself, which the browser tool may never open")

	ownPortsMu sync.RWMutex
	ownPorts   func() []int
)

// SetOwnPorts names the ports of the launcher and the gateway. The browser tool
// cannot open them on this computer, whatever the user allows: an agent could
// otherwise change its own permissions.
func SetOwnPorts(ports func() []int) {
	ownPortsMu.Lock()
	defer ownPortsMu.Unlock()
	ownPorts = ports
}

// refuseOwnPorts runs right before every connection, with the resolved address.
func refuseOwnPorts(_, address string, _ syscall.RawConn) error {
	ownPortsMu.RLock()
	ports := ownPorts
	ownPortsMu.RUnlock()
	if ports == nil {
		return nil
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return err
	}
	for _, own := range ports() {
		if own == port && isThisComputer(host) {
			return errOwnPort
		}
	}
	return nil
}

func isThisComputer(host string) bool {
	host, _, _ = strings.Cut(host, "%")
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// refusals remembers why the proxy refused a host. For https pages the browser shows
// only a connection error, so the tool looks here.
type refusals struct {
	mu      sync.Mutex
	entries map[string]refusal
}

type refusal struct {
	reason string
	at     time.Time
}

func (r *refusals) add(host, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[string]refusal)
	}
	for old, entry := range r.entries {
		if time.Since(entry.at) > 10*time.Minute {
			delete(r.entries, old)
		}
	}
	r.entries[canonicalHost(host)] = refusal{reason, time.Now()}
}

func (r *refusals) since(host string, start time.Time) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, ok := r.entries[canonicalHost(host)]; ok && !entry.at.Before(start) {
		return entry.reason
	}
	return ""
}

// LocalRefusal is the text for a local address that the user has not allowed.
func LocalRefusal(host string) string {
	what := "a device in the local network"
	if HostScope(host) == ScopeComputer {
		what = "this computer itself"
	}
	return fmt.Sprintf("%s is %s and not a public website. The browser tool opens it only after the user "+
		"allows exactly this address: Tools > Browser > Allowed domains.", host, what)
}

func leadsIntoLocalNetwork(host string) string {
	return fmt.Sprintf("%s leads to an address in the local network. The browser tool does not open that under the "+
		"name of a public website. A device at home can be allowed with its own IP address or local name.", host)
}
