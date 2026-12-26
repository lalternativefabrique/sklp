//go:build linux

package spacenet

import (
	"strings"
	"testing"
	"time"
)

// No allowlist must render no rules at all: egress stays open, so an existing
// space is untouched by the feature's mere existence.
func TestAllowEgressRules_EmptyRendersNothing(t *testing.T) {
	if got := allowEgressRules("10.88.0.0/24", "tap0", nil); got != "" {
		t.Errorf("an empty allowlist rendered rules:\n%s", got)
	}
}

// The drop must come last, and every allowed destination before it: nft
// evaluates in order, so a drop placed first would deny what follows it.
func TestAllowEgressRules_DropIsLast(t *testing.T) {
	rules := allowEgressRules("10.88.0.0/24", "tap0", []string{"1.2.3.4/32", "8.8.8.8/32"})
	lines := strings.Split(strings.TrimSpace(rules), "\n")

	last := lines[len(lines)-1]
	if !strings.Contains(last, "drop") {
		t.Fatalf("last rule is %q, want the default-deny drop", last)
	}
	for i, l := range lines[:len(lines)-1] {
		if strings.Contains(l, " drop") {
			t.Errorf("line %d drops before the allowlist is evaluated: %q", i, l)
		}
	}
	for _, cidr := range []string{"1.2.3.4/32", "8.8.8.8/32"} {
		if !strings.Contains(rules, cidr) {
			t.Errorf("allowed destination %s is missing from the ruleset", cidr)
		}
	}
}

// DNS must survive the allowlist: the space resolver forwards upstream through
// the tap, and denying that would break name resolution for the very
// destinations the allowlist permits.
func TestAllowEgressRules_DNSStaysReachable(t *testing.T) {
	rules := allowEgressRules("10.88.0.0/24", "tap0", []string{"1.2.3.4/32"})
	for _, want := range []string{"udp dport 53 accept", "tcp dport 53 accept"} {
		if !strings.Contains(rules, want) {
			t.Errorf("ruleset does not keep DNS reachable (%q missing)", want)
		}
	}
}

// Replies to an allowed outbound connection must not be mistaken for fresh
// inbound traffic, so established flows are accepted before anything else.
func TestAllowEgressRules_EstablishedAcceptedFirst(t *testing.T) {
	rules := allowEgressRules("10.88.0.0/24", "tap0", []string{"1.2.3.4/32"})
	lines := strings.Split(strings.TrimSpace(rules), "\n")
	var ctIdx, dropIdx = -1, -1
	for i, l := range lines {
		if strings.Contains(l, "ct state established,related accept") {
			ctIdx = i
		}
		if strings.Contains(l, "drop") {
			dropIdx = i
		}
	}
	if ctIdx < 0 {
		t.Fatal("no established,related accept rule")
	}
	if dropIdx >= 0 && ctIdx > dropIdx {
		t.Error("established flows are evaluated after the drop, so replies are denied")
	}
}

// With domains, containers may only use the space resolver: an open port 53
// would let them resolve, and leak data through, any name.
func TestAllowEgressRules_DomainsCloseDirectDNSAndAllowTheResolvedSet(t *testing.T) {
	rules := allowEgressRules("10.88.0.0/24", "tap0", []string{"1.2.3.4/32", "*.scw.cloud"})
	if strings.Contains(rules, "dport 53") {
		t.Errorf("direct DNS stays open under a domain allowlist:\n%s", rules)
	}
	lines := strings.Split(strings.TrimSpace(rules), "\n")
	set, drop := -1, -1
	for i, l := range lines {
		if strings.Contains(l, "ip daddr @resolved accept") {
			set = i
		}
		if strings.HasSuffix(l, "counter drop") {
			drop = i
		}
	}
	if set < 0 || drop != len(lines)-1 || set > drop {
		t.Fatalf("resolved set rule at %d, counted drop at %d of %d:\n%s", set, drop, len(lines), rules)
	}
	if strings.Contains(rules, "scw.cloud") {
		t.Errorf("a domain leaked into the ruleset as a destination:\n%s", rules)
	}
}

func TestOpenResolvedRules_RefreshesEachAddressAtomically(t *testing.T) {
	got := openResolvedRules([]string{"203.0.113.7"}, 10*time.Minute)
	want := "add element ip sklp_spacenet_egress resolved { 203.0.113.7 }\n" +
		"delete element ip sklp_spacenet_egress resolved { 203.0.113.7 }\n" +
		"add element ip sklp_spacenet_egress resolved { 203.0.113.7 timeout 600s }\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
