//go:build linux

package spacenet

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/lalternativefabrique/sklp/internal/config"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

const (
	kernelMeshSet      = "mesh_ifs"
	kernelEgressTable  = "sklp_space_egress"
	kernelEgressPrefix = "skeg-"
	kernelEgressIf     = "eg0"
	// DefaultFlowBudget is how many tracked flows one space may hold out of the node.
	DefaultFlowBudget = 8192
)

const (
	egressPathKernel = "kernel"
	egressPathSlirp  = "slirp"
)

var kernelEgressRange = net.IPNet{IP: net.IPv4(100, 127, 0, 0).To4(), Mask: net.CIDRMask(16, 32)}

var kernelEgressBlocked = []string{"10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16"}

var gatewayPorts = []int{9080, 9443}

type kernelLink struct {
	host      string
	hostIP    net.IP
	spaceCIDR string
}

func kernelEgressUsable(allowHost bool) bool {
	if allowHost || os.Getenv(config.EnvVMGuest) != "" {
		return false
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return false
	}
	return data[0].Effective&(1<<unix.CAP_NET_ADMIN) != 0
}

func kernelLinkName(space string) string {
	return kernelEgressPrefix + nameFrag(space, 10)
}

func blockAddr(index uint32) (host, peer net.IP) {
	base := binary.BigEndian.Uint32(kernelEgressRange.IP) + index*4
	host, peer = make(net.IP, 4), make(net.IP, 4)
	binary.BigEndian.PutUint32(host, base+1)
	binary.BigEndian.PutUint32(peer, base+2)
	return host, peer
}

func pickBlock(space string, taken map[string]bool) (uint32, error) {
	sum := sha256.Sum256([]byte(space))
	const blocks = 1 << 14
	start := binary.BigEndian.Uint32(sum[:4]) % blocks
	for i := uint32(0); i < blocks; i++ {
		idx := (start + i) % blocks
		host, _ := blockAddr(idx)
		if !taken[host.String()] {
			return idx, nil
		}
	}
	return 0, errors.New("no free egress link address")
}

func takenEgressAddrs() (map[string]bool, error) {
	addrs, err := netlink.AddrList(nil, unix.AF_INET)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, a := range addrs {
		if kernelEgressRange.Contains(a.IP) {
			taken[a.IP.String()] = true
		}
	}
	return taken, nil
}

func lockEgressAlloc() (func(), error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.OpenFile(filepath.Join(dir, "sklp-space-egress.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); f.Close() }, nil
}

func createKernelLink(space string, pid int) (link kernelLink, peer string, err error) {
	unlock, err := lockEgressAlloc()
	if err != nil {
		return link, "", fmt.Errorf("egress link lock: %w", err)
	}
	defer unlock()

	name := kernelLinkName(space)
	if stale, e := netlink.LinkByName(name); e == nil {
		_ = netlink.LinkDel(stale)
	}
	taken, err := takenEgressAddrs()
	if err != nil {
		return link, "", fmt.Errorf("egress link addresses: %w", err)
	}
	idx, err := pickBlock(space, taken)
	if err != nil {
		return link, "", err
	}
	hostIP, peerIP := blockAddr(idx)
	peer = "skep-" + nameFrag(space, 10)
	veth := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: name}, PeerName: peer}
	if err := netlink.LinkAdd(veth); err != nil {
		return link, "", fmt.Errorf("egress veth %s: %w", name, err)
	}
	defer func() {
		if err != nil {
			_ = netlink.LinkDel(veth)
		}
	}()
	if err = netlink.AddrAdd(veth, &netlink.Addr{IPNet: &net.IPNet{IP: hostIP, Mask: net.CIDRMask(30, 32)}}); err != nil {
		return link, "", fmt.Errorf("egress veth %s address: %w", name, err)
	}
	if err = netlink.LinkSetUp(veth); err != nil {
		return link, "", fmt.Errorf("egress veth %s up: %w", name, err)
	}
	p, err := netlink.LinkByName(peer)
	if err != nil {
		return link, "", fmt.Errorf("egress veth peer %s: %w", peer, err)
	}
	if err = netlink.LinkSetNsPid(p, pid); err != nil {
		return link, "", fmt.Errorf("move egress veth into the space (pid %d): %w", pid, err)
	}
	return kernelLink{host: name, hostIP: hostIP, spaceCIDR: fmt.Sprintf("%s/30", peerIP)}, peer, nil
}

func deleteKernelLink(name string) {
	if l, err := netlink.LinkByName(name); err == nil {
		_ = netlink.LinkDel(l)
	}
}

func configureKernelLink(peer, cidr, gw string) error {
	l, err := netlink.LinkByName(peer)
	if err != nil {
		return fmt.Errorf("egress veth %s in the space: %w", peer, err)
	}
	if err := netlink.LinkSetName(l, kernelEgressIf); err != nil {
		return fmt.Errorf("rename %s to %s: %w", peer, kernelEgressIf, err)
	}
	addr, err := netlink.ParseAddr(cidr)
	if err != nil {
		return err
	}
	if err := netlink.AddrAdd(l, addr); err != nil {
		return fmt.Errorf("%s address: %w", kernelEgressIf, err)
	}
	if err := netlink.LinkSetUp(l); err != nil {
		return fmt.Errorf("%s up: %w", kernelEgressIf, err)
	}
	if lo, err := netlink.LinkByName("lo"); err == nil {
		_ = netlink.LinkSetUp(lo)
	}
	route := &netlink.Route{LinkIndex: l.Attrs().Index, Gw: net.ParseIP(gw), Family: unix.AF_INET}
	if err := netlink.RouteReplace(route); err != nil {
		return fmt.Errorf("default route via %s: %w", gw, err)
	}
	return nil
}

// kernelEgressRules is the node's half of every space's egress, shared by all
// of them and keyed on the skeg- links. The pass_through identity dnat gives
// a space's outbound flow its nat binding before the gateway's :80/:443
// redirect sees it, which otherwise sends the flow to the node's own mux.
// A space that declared the mesh (ADR-008) is in mesh_ifs: only those reach
// the wg0 subnet, which the private-range drop otherwise covers.
func kernelEgressRules(budget int, controllerIP, meshNet string, meshIfs []string, transitGuard bool) string {
	var b strings.Builder
	t := kernelEgressTable
	w := kernelEgressPrefix + "*"
	fmt.Fprintf(&b, "add table ip %s\ndelete table ip %s\n", t, t)
	fmt.Fprintf(&b, "table ip %s {\n", t)
	fmt.Fprintf(&b, "  set flows { type ifname; size 65535; flags dynamic; }\n")
	fmt.Fprintf(&b, "  set %s { type ifname;", kernelMeshSet)
	if len(meshIfs) > 0 {
		fmt.Fprintf(&b, " elements = { %s };", quotedList(meshIfs))
	}
	fmt.Fprintf(&b, " }\n")
	fmt.Fprintf(&b, "  ct timeout flow_tcp { protocol tcp; l3proto ip; policy = { established: 3600, close_wait: 60, fin_wait: 120, last_ack: 30, time_wait: 120 }; }\n")
	fmt.Fprintf(&b, "  chain timeouts { type filter hook prerouting priority raw; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q meta l4proto tcp ct timeout set \"flow_tcp\"\n  }\n", w)
	fmt.Fprintf(&b, "  chain pass_through { type nat hook prerouting priority dstnat - 50; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q fib daddr type != local dnat to ip daddr\n  }\n", w)
	fmt.Fprintf(&b, "  chain forward { type filter hook forward priority filter; policy accept;\n")
	fmt.Fprintf(&b, "    oifname %q ct state established,related accept\n", w)
	fmt.Fprintf(&b, "    oifname %q drop\n", w)
	if meshNet != "" {
		fmt.Fprintf(&b, "    iifname @%s ip daddr %s accept\n", kernelMeshSet, meshNet)
	}
	fmt.Fprintf(&b, "    iifname %q ip daddr { %s } counter drop\n", w, strings.Join(kernelEgressBlocked, ", "))
	fmt.Fprintf(&b, "    iifname %q meta l4proto { tcp, udp } th dport 53 accept\n", w)
	fmt.Fprintf(&b, "    iifname %q ct state new meta l4proto tcp add @flows { iifname ct count over %d } counter reject with tcp reset\n", w, budget)
	fmt.Fprintf(&b, "    iifname %q ct state new add @flows { iifname ct count over %d } counter reject\n", w, budget)
	if transitGuard {
		fmt.Fprintf(&b, "    iifname != %q oifname != %q drop\n", w, w)
	}
	fmt.Fprintf(&b, "  }\n")
	fmt.Fprintf(&b, "  chain input { type filter hook input priority filter; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q ct state established,related accept\n", w)
	fmt.Fprintf(&b, "    iifname %q tcp dport %s accept\n", w, portLiteral(gatewayPorts))
	if controllerIP != "" {
		fmt.Fprintf(&b, "    iifname %q ip daddr %s accept\n", w, strings.TrimSuffix(controllerIP, "/32"))
	}
	if meshNet != "" {
		fmt.Fprintf(&b, "    iifname @%s ip daddr %s accept\n", kernelMeshSet, meshNet)
	}
	fmt.Fprintf(&b, "    iifname %q counter drop\n  }\n", w)
	fmt.Fprintf(&b, "  chain postrouting { type nat hook postrouting priority srcnat; policy accept;\n")
	fmt.Fprintf(&b, "    ip saddr %s oifname != %q masquerade\n  }\n", kernelEgressRange.String(), w)
	fmt.Fprintf(&b, "}\n")
	return b.String()
}

func rulesMarker(script string) string {
	sum := sha256.Sum256([]byte(script))
	return hex.EncodeToString(sum[:8])
}

// ensureKernelEgressRules installs the node's half once per ruleset: a space
// that starts while it is already in force leaves it, and the flow counts it
// holds, untouched. A reinstall keeps the mesh membership of the links that
// still exist. When forwarding was off, sklet turns it on for the skeg- links
// only: the transit guard keeps the node from routing anything else.
func ensureKernelEgressRules(budget int, controllerIP, meshNet string) error {
	fwd, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if err != nil {
		return fmt.Errorf("read ip_forward: %w", err)
	}
	existing, _ := exec.Command("nft", "list", "table", "ip", kernelEgressTable).Output()
	ownsForwarding := strings.TrimSpace(string(fwd)) == "0" || strings.Contains(string(existing), "iifname != \""+kernelEgressPrefix)
	marker := rulesMarker(kernelEgressRules(budget, controllerIP, meshNet, nil, ownsForwarding))
	if strings.Contains(string(existing), "comment \""+marker+"\"") {
		return nil
	}
	script := kernelEgressRules(budget, controllerIP, meshNet, liveMeshLinks(string(existing)), ownsForwarding)
	script = strings.Replace(script, fmt.Sprintf("table ip %s {\n", kernelEgressTable), fmt.Sprintf("table ip %s {\n  comment %q\n", kernelEgressTable, marker), 1)
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft %s: %w (%s)", kernelEgressTable, err, strings.TrimSpace(string(out)))
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644); err != nil {
		return fmt.Errorf("enable ip_forward: %w", err)
	}
	return nil
}

// kernelFlows counts what the budget's ct count holds for a space: DNS is
// outside it and, like the kernel's conncount, a TCP flow in time_wait or
// close no longer counts.
func kernelFlows(spaceIP net.IP) (int, error) {
	flows, err := netlink.ConntrackTableList(netlink.ConntrackTable, unix.AF_INET)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range flows {
		if f.Forward.SrcIP.Equal(spaceIP) && holdsBudget(f) {
			n++
		}
	}
	return n, nil
}

func holdsBudget(f *netlink.ConntrackFlow) bool {
	if f.Forward.DstPort == 53 {
		return false
	}
	tcp, ok := f.ProtoInfo.(*netlink.ProtoInfoTCP)
	if !ok {
		return true
	}
	return tcp.State != nl.TCP_CONNTRACK_TIME_WAIT && tcp.State != nl.TCP_CONNTRACK_CLOSE
}

var meshSetElements = regexp.MustCompile(`set ` + kernelMeshSet + ` \{[^}]*?elements = \{([^}]*)\}`)
var kernelLinkRef = regexp.MustCompile(`"(` + kernelEgressPrefix + `[0-9a-f]+)"`)

func meshLinksIn(table string) []string {
	m := meshSetElements.FindStringSubmatch(table)
	if m == nil {
		return nil
	}
	var out []string
	for _, l := range kernelLinkRef.FindAllStringSubmatch(m[1], -1) {
		out = append(out, l[1])
	}
	return out
}

func liveMeshLinks(table string) []string {
	var out []string
	for _, l := range meshLinksIn(table) {
		if _, err := netlink.LinkByName(l); err == nil {
			out = append(out, l)
		}
	}
	return out
}

func setMeshMember(link string, member bool) error {
	verb := "delete"
	if member {
		verb = "add"
	}
	out, err := exec.Command("nft", verb, "element", "ip", kernelEgressTable, kernelMeshSet, "{ "+strconv.Quote(link)+" }").CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft %s element %s: %w (%s)", verb, link, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func quotedList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = strconv.Quote(n)
	}
	return strings.Join(q, ", ")
}

// attachKernel runs with c.mu held.
// attachKernel runs with c.mu held.
func (c *SpaceNet) attachKernel(controllerIP string, allowMesh bool) (stop func(), err error) {
	meshNet, _ := wgAllowAddr()
	if err := ensureKernelEgressRules(DefaultFlowBudget, controllerIP, meshNet); err != nil {
		return nil, err
	}
	link, peer, err := createKernelLink(c.name, c.worker.Process.Pid)
	if err != nil {
		return nil, err
	}
	rep, err := c.send(command{Op: "egressLink", Peer: peer, CIDR: link.spaceCIDR, GwIP: link.hostIP.String()})
	if err == nil && !rep.OK {
		err = errors.New(rep.Error)
	}
	if err == nil && allowMesh && meshNet != "" {
		err = setMeshMember(link.host, true)
	}
	if err != nil {
		deleteKernelLink(link.host)
		return nil, fmt.Errorf("configure %s: %w", kernelEgressIf, err)
	}
	c.egressLink = link
	return func() {
		if allowMesh && meshNet != "" {
			_ = setMeshMember(link.host, false)
		}
		deleteKernelLink(link.host)
	}, nil
}

func (l kernelLink) spaceIP() net.IP {
	ip, _, err := net.ParseCIDR(l.spaceCIDR)
	if err != nil {
		return nil
	}
	return ip
}
