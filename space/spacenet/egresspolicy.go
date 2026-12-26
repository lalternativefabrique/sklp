package spacenet

import (
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lalternativefabrique/sklp/space/egress"
)

// minOpenFor keeps a resolved address open at least this long, whatever TTL
// the answer carried: a connection opened later than a short TTL must still
// leave, and flows already established outlive the set entry anyway.
const minOpenFor = 5 * time.Minute

// egressPolicy is the share of a space's allowlist the resolver enforces:
// the domains it may resolve, and how it opens their addresses in the
// firewall. Without domains the resolver forwards every name, as before.
type egressPolicy struct {
	mu      sync.RWMutex
	domains []string
	open    func(ips []string, openFor time.Duration) error
	refused atomic.Uint64

	namesMu sync.Mutex
	names   map[string]uint64
}

func newEgressPolicy(open func(ips []string, openFor time.Duration) error) *egressPolicy {
	return &egressPolicy{open: open}
}

func (p *egressPolicy) setDomains(domains []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.domains = append([]string(nil), domains...)
}

func (p *egressPolicy) filtering() bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.domains) > 0
}

func (p *egressPolicy) allows(name string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return egress.Allows(p.domains, name)
}

// maxNames bounds what a space's lookups can make the worker hold.
const maxNames = 512

// asked counts an external name the space looked up, allowed or not, so
// the node can tell what a space really reaches before its list is written.
func (p *egressPolicy) asked(name string) {
	if p == nil {
		return
	}
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	p.namesMu.Lock()
	defer p.namesMu.Unlock()
	if p.names == nil {
		p.names = map[string]uint64{}
	}
	if _, seen := p.names[name]; seen || len(p.names) < maxNames {
		p.names[name]++
	}
}

func (p *egressPolicy) askedNames() map[string]uint64 {
	if p == nil {
		return nil
	}
	p.namesMu.Lock()
	defer p.namesMu.Unlock()
	return maps.Clone(p.names)
}

func openFor(ttl uint32) time.Duration {
	if d := time.Duration(ttl) * time.Second; d > minOpenFor {
		return d
	}
	return minOpenFor
}
