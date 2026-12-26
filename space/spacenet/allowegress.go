//go:build linux

package spacenet

import (
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/lalternativefabrique/sklp/space/egress"
)

// resolvedSet holds the addresses the space resolver opened for an allowed
// domain; each entry expires on its own.
const resolvedSet = "resolved"

// allowEgressRules renders the nft forward chain that turns a space's Internet
// egress into an allowlist. An empty list renders nothing at all, so a space
// that declares no allowlist keeps the open egress it had — the filter is
// opt-in, never a silent new default.
//
// The chain only governs traffic LEAVING via the slirp tap. East-west traffic
// on the bridge never matches oifname, so services keep reaching each other by
// name whatever the allowlist says. Established flows are accepted first so a
// reply is not mistaken for a fresh outbound connection.
//
// CIDR entries are allowed as they are. Domain entries are opened on demand:
// the space resolver adds each address it hands out for an allowed name to
// the resolved set. With domains, a container may not query any resolver but
// the space's own, or it could resolve, and leak data through, any name; the
// resolver's own upstream queries leave from the tap address, not the bridge
// subnet, so the drop never reaches them. With CIDRs only, DNS stays open as
// before.
//
// Every dropped packet is counted, so a refusal is visible.
func allowEgressRules(subnet, tap string, allow []string) string {
	if len(allow) == 0 {
		return ""
	}
	cidrs, domains := egress.Split(allow)
	var b strings.Builder
	fmt.Fprintf(&b, "add chain ip %[1]s forward { type filter hook forward priority 0 ; policy accept ; }\n", egressTable)
	fmt.Fprintf(&b, "add rule ip %[1]s forward ct state established,related accept\n", egressTable)
	if len(domains) == 0 {
		fmt.Fprintf(&b, "add rule ip %[1]s forward oifname \"%[2]s\" udp dport 53 accept\n", egressTable, tap)
		fmt.Fprintf(&b, "add rule ip %[1]s forward oifname \"%[2]s\" tcp dport 53 accept\n", egressTable, tap)
	}
	for _, cidr := range cidrs {
		fmt.Fprintf(&b, "add rule ip %[1]s forward ip saddr %[2]s oifname \"%[3]s\" ip daddr %[4]s accept\n",
			egressTable, subnet, tap, cidr)
	}
	if len(domains) > 0 {
		fmt.Fprintf(&b, "add set ip %[1]s %[2]s { type ipv4_addr ; flags timeout ; }\n", egressTable, resolvedSet)
		fmt.Fprintf(&b, "add rule ip %[1]s forward ip saddr %[2]s oifname \"%[3]s\" ip daddr @%[4]s accept\n",
			egressTable, subnet, tap, resolvedSet)
	}
	fmt.Fprintf(&b, "add rule ip %[1]s forward ip saddr %[2]s oifname \"%[3]s\" counter drop\n", egressTable, subnet, tap)
	return b.String()
}

// openResolvedRules renders one atomic script opening the addresses for
// openFor. nft does not refresh the timeout of an element already in a set, so
// each one is ensured, removed and added back: an address resolved again stays
// open as long as the newest answer says.
func openResolvedRules(ips []string, openFor time.Duration) string {
	secs := int(openFor / time.Second)
	var b strings.Builder
	for _, ip := range ips {
		fmt.Fprintf(&b, "add element ip %[1]s %[2]s { %[3]s }\n", egressTable, resolvedSet, ip)
		fmt.Fprintf(&b, "delete element ip %[1]s %[2]s { %[3]s }\n", egressTable, resolvedSet, ip)
		fmt.Fprintf(&b, "add element ip %[1]s %[2]s { %[3]s timeout %[4]ds }\n", egressTable, resolvedSet, ip, secs)
	}
	return b.String()
}

// openResolved runs inside the worker on its netns thread.
func openResolved(ips []string, openFor time.Duration) error {
	return runNft(openResolvedRules(ips, openFor))
}

func runNft(script string) error {
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
