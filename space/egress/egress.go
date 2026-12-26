// Package egress reads a space's Internet allowlist: each entry is an IPv4
// address, a CIDR, or a domain the space may resolve and reach.
package egress

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"
)

var domainPattern = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Normalize validates every entry and returns it canonical: a bare address
// becomes a /32, a domain is lowercased without its trailing dot. An entry it
// cannot read is an error, never a skip: dropping one silently would leave a
// space believing it filters a destination it does not.
func Normalize(entries []string) ([]string, error) {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(e); err == nil {
			out = append(out, e)
			continue
		}
		if ip := net.ParseIP(e); ip != nil && ip.To4() != nil {
			out = append(out, ip.String()+"/32")
			continue
		}
		d := strings.ToLower(strings.TrimSuffix(e, "."))
		if domainPattern.MatchString(d) {
			out = append(out, d)
			continue
		}
		return nil, fmt.Errorf("allow_egress %q is not an IPv4 address, a CIDR or a domain", e)
	}
	return out, nil
}

// Split separates normalized entries into the CIDRs the firewall allows as
// they are and the domains the space resolver opens on demand.
func Split(entries []string) (cidrs, domains []string) {
	for _, e := range entries {
		if strings.Contains(e, "/") {
			cidrs = append(cidrs, e)
		} else {
			domains = append(domains, e)
		}
	}
	return cidrs, domains
}

// Allows reports whether name may be resolved under the domain patterns: a
// plain pattern matches itself, "*.example.eu" matches any name under
// example.eu but not example.eu itself.
func Allows(domains []string, name string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, d := range domains {
		if rest, wild := strings.CutPrefix(d, "*."); wild {
			if strings.HasSuffix(name, "."+rest) {
				return true
			}
		} else if name == d {
			return true
		}
	}
	return false
}

// Report is a space's outbound filter as the node observes it: the allowlist
// it was given, the hash of the rules the kernel holds, and what the filter
// refused since the space started.
type Report struct {
	Allow          []string `json:"allow"`
	Filtering      bool     `json:"filtering"`
	RulesetSHA256  string   `json:"ruleset_sha256,omitempty"`
	DroppedPackets uint64   `json:"dropped_packets"`
	RefusedNames   uint64   `json:"refused_names"`
	// Names counts every external name the space looked up since it started,
	// allowed or not, up to 512 names.
	Names      map[string]uint64 `json:"names,omitempty"`
	ObservedAt time.Time         `json:"observed_at"`
	// OpenFiles is what the space's outbound path holds, one descriptor per
	// flow, out of OpenFilesLimit. Both are zero when they cannot be read.
	OpenFiles      int `json:"open_files,omitempty"`
	OpenFilesLimit int `json:"open_files_limit,omitempty"`
	// Path is how the space leaves the node: "kernel" or "slirp". On the
	// kernel path Flows counts the node's tracked flows out of FlowBudget.
	Path       string `json:"path,omitempty"`
	Flows      int    `json:"flows,omitempty"`
	FlowBudget int    `json:"flow_budget,omitempty"`
}
