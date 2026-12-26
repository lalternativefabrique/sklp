//go:build linux

package spacenet

import (
	"slices"
	"strings"
	"testing"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
)

func TestBlockAddrPairsAreInsideTheRange(t *testing.T) {
	host, peer := blockAddr(0)
	if host.String() != "100.127.0.1" || peer.String() != "100.127.0.2" {
		t.Fatalf("block 0 = %s/%s", host, peer)
	}
	host, peer = blockAddr(1<<14 - 1)
	if host.String() != "100.127.255.253" || peer.String() != "100.127.255.254" {
		t.Fatalf("last block = %s/%s", host, peer)
	}
}

func TestPickBlockSkipsATakenAddress(t *testing.T) {
	first, err := pickBlock("bench", nil)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := blockAddr(first)
	again, err := pickBlock("bench", map[string]bool{host.String(): true})
	if err != nil {
		t.Fatal(err)
	}
	if again == first {
		t.Fatalf("picked the taken block %d again", first)
	}
	if other, _ := pickBlock("bench", nil); other != first {
		t.Fatalf("the same space moved from block %d to %d", first, other)
	}
}

func TestKernelEgressRules(t *testing.T) {
	rules := kernelEgressRules(1024, "10.99.0.1/32", "10.90.0.0/24", nil, false)
	for _, want := range []string{
		`iifname "skeg-*" fib daddr type != local dnat to ip daddr`,
		`add @flows { iifname ct count over 1024 } counter reject with tcp reset`,
		`iifname "skeg-*" meta l4proto { tcp, udp } th dport 53 accept`,
		`ip daddr { 10.0.0.0/8, 100.64.0.0/10, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16 } counter drop`,
		`iifname "skeg-*" tcp dport { 9080, 9443 } accept`,
		`iifname "skeg-*" ip daddr 10.99.0.1 accept`,
		`ip saddr 100.127.0.0/16 oifname != "skeg-*" masquerade`,
		`set mesh_ifs { type ifname; }`,
		`established: 3600`,
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("rules lack %q", want)
		}
	}
	if strings.Contains(rules, `iifname != "skeg-*" oifname != "skeg-*" drop`) {
		t.Error("transit guard present on a node whose forwarding sklet does not own")
	}
	guarded := kernelEgressRules(1024, "", "", nil, true)
	if !strings.Contains(guarded, `iifname != "skeg-*" oifname != "skeg-*" drop`) {
		t.Error("transit guard missing on a node where sklet turned forwarding on")
	}
	if strings.Contains(guarded, "@mesh_ifs ip daddr") || strings.Contains(guarded, "ip daddr  accept") {
		t.Error("mesh or controller rule rendered on a node without them")
	}
}

func TestDNSLeavesBeforeTheBudgetCountsIt(t *testing.T) {
	rules := kernelEgressRules(DefaultFlowBudget, "", "", nil, false)
	dns := strings.Index(rules, "th dport 53 accept")
	budget := strings.Index(rules, "add @flows")
	blocked := strings.Index(rules, "ip daddr { 10.0.0.0/8")
	if dns < 0 || budget < 0 || dns > budget || dns < blocked {
		t.Fatalf("dns must be accepted after the private-range drop and before the budget:\n%s", rules)
	}
}

func TestOnlyAMeshSpaceReachesTheMeshThroughThePrivateRangeDrop(t *testing.T) {
	rules := kernelEgressRules(1024, "", "10.90.0.0/24", []string{"skeg-0123456789"}, false)
	forward := rules[strings.Index(rules, "chain forward"):strings.Index(rules, "chain input")]
	mesh := strings.Index(forward, `iifname @mesh_ifs ip daddr 10.90.0.0/24 accept`)
	drop := strings.Index(forward, `ip daddr { 10.0.0.0/8`)
	if mesh < 0 || drop < 0 || mesh > drop {
		t.Fatalf("mesh accept must come before the private-range drop:\n%s", forward)
	}
	if !strings.Contains(rules, `set mesh_ifs { type ifname; elements = { "skeg-0123456789" }; }`) {
		t.Errorf("mesh member missing:\n%s", rules)
	}
	if strings.Contains(forward, `iifname "skeg-*" ip daddr 10.90.0.0/24 accept`) {
		t.Error("the mesh is opened to every space")
	}
}

func TestAReinstallReadsTheMeshMembersBack(t *testing.T) {
	listed := `table ip sklp_space_egress {
	comment "abc"
	set flows {
		type ifname
		size 65535
		flags dynamic
		elements = { "skeg-aaaaaaaaaa" }
	}
	set mesh_ifs {
		type ifname
		elements = { "skeg-0123456789",
			     "skeg-abcdef0123" }
	}
}`
	got := meshLinksIn(listed)
	if !slices.Equal(got, []string{"skeg-0123456789", "skeg-abcdef0123"}) {
		t.Fatalf("got %v", got)
	}
	if got := meshLinksIn("table ip sklp_space_egress {\n\tset mesh_ifs {\n\t\ttype ifname\n\t}\n}"); got != nil {
		t.Fatalf("empty set gave %v", got)
	}
}

func TestAClosedTCPFlowNoLongerHoldsTheBudget(t *testing.T) {
	for state, holds := range map[uint8]bool{
		nl.TCP_CONNTRACK_ESTABLISHED: true,
		nl.TCP_CONNTRACK_FIN_WAIT:    true,
		nl.TCP_CONNTRACK_TIME_WAIT:   false,
		nl.TCP_CONNTRACK_CLOSE:       false,
	} {
		if got := holdsBudget(&netlink.ConntrackFlow{ProtoInfo: &netlink.ProtoInfoTCP{State: state}}); got != holds {
			t.Errorf("tcp state %d holds the budget: %v", state, got)
		}
	}
	if !holdsBudget(&netlink.ConntrackFlow{}) {
		t.Error("a udp flow does not hold the budget")
	}
	if holdsBudget(&netlink.ConntrackFlow{Forward: netlink.IPTuple{DstPort: 53}}) {
		t.Error("a dns lookup holds the budget")
	}
}

func TestKernelLinkNamesFitAnInterfaceName(t *testing.T) {
	if n := kernelLinkName("a-very-long-space-name-indeed"); len(n) > 15 {
		t.Fatalf("%q is longer than IFNAMSIZ-1", n)
	}
}
