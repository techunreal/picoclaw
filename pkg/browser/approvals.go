package browser

import (
	"sync"
	"time"
)

// ApprovalStore has the sites that the user always allowed since this process started. The
// launcher also writes them into the config. The questions are in pkg/permission.
type ApprovalStore struct {
	mu     sync.Mutex
	always map[string]struct{}
}

// NewApprovalStore creates an empty approval store.
func NewApprovalStore() *ApprovalStore { return &ApprovalStore{always: make(map[string]struct{})} }

var defaultApprovals = NewApprovalStore()

// DefaultApprovals returns the process-wide approval store used by the tool.
func DefaultApprovals() *ApprovalStore { return defaultApprovals }

// AddAlwaysAllowed remembers a domain until the process restarts.
func (s *ApprovalStore) AddAlwaysAllowed(domain string) {
	domain = NormalizeDomainPattern(domain)
	if domain == "" {
		return
	}
	s.mu.Lock()
	s.always[domain] = struct{}{}
	s.mu.Unlock()
	allowProxyHostForever(domain)
}

// IsAlwaysAllowed reports whether the domain was approved with "Always allow".
func (s *ApprovalStore) IsAlwaysAllowed(domain string) bool {
	domain = NormalizeDomainPattern(domain)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.always[domain]
	return ok
}

// AllowTemporarily permits a host through the browser proxy for ttl.
func AllowTemporarily(host string, ttl time.Duration) {
	allowProxyHostTemporarily(host, ttl)
}

// AllowHostAlways permits a host through the proxy and records it in the store.
func AllowHostAlways(host string) {
	DefaultApprovals().AddAlwaysAllowed(host)
}
