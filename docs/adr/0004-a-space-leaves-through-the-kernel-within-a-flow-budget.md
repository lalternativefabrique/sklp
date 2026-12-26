# 0004 — A space leaves through the kernel, within a flow budget

## Context

A space reaches the Internet through slirp4netns: one process per space,
attached to the space netns's `tap0`, which terminates every outbound TCP
flow and opens its own socket for it on the node. Each flow costs slirp one
file descriptor, and slirp runs with a soft limit of 1024. That limit is a
fuse kept on purpose: an earlier incident showed that one space without a
bound can take a whole server down.

On 2026-12-22 the fuse tripped on tornad (buul.fr):

- slirp sat at 1024 of 1024 descriptors;
- new flows and the space resolver's upstream queries were lost, at 37 to
  73 %;
- nothing reported it, and search returned nothing;
- the app's own connection hygiene, once fixed, left the count between 748
  and 962.

311 of those descriptors were flows the app had closed and the remote never
closed: half-closed sockets over 163 remotes, unchanged since slirp started a
day earlier. slirp holds both ends of every flow. A socket it still owns is
never orphaned, so the node's `tcp_fin_timeout` never reaps it, and libslirp
has no timer of its own for that state. Every space that talks to many
external hosts loses budget for good until slirp restarts, however well the
app behaves.

The alternatives weighed:

- **Keep slirp and restart it periodically.** This hides the leak and cuts
  the space at every restart.
- **pasta (passt).** It resets an idle flow after two hours only, and its FIN
  timeout is being removed upstream. The budget is still descriptors.
- **bypass4netns.** It hands the app host sockets and so bypasses the space's
  egress filter (ADR 0003).
- **An explicit HTTP/SOCKS proxy.** Apps would have to opt in, and non-HTTP
  traffic stays uncovered. It remains a later complement for filtering by
  name at the connection.
- **Another user-space stack** (netstack, vpnkit) has the same ownership
  problem.

## Decision

On a Linux node, a space's egress leaves through the node's kernel, not
through a user-space NAT.

- **Only the last hop changes.** The space netns keeps its bridge, its
  egress table, `allow_egress`, its resolver and its host guard (ADR 0003).
  sklet creates a veth pair in the node's netns and moves one end into the
  space netns, where it replaces `tap0` as the default route. sklet already
  holds `cap_net_admin` on the node, for the mesh, and owns the space's user
  namespace.
- **The node forwards, it does not terminate.** A node-side nft table per
  space masquerades the space's traffic out of the uplink. It drops anything
  aimed at the node, the mesh, another space or the cloud metadata
  addresses, so the space reaches no more than it did through slirp.
- **The fuse becomes a budget.** The space's egress table counts its
  connections (`ct count`) and rejects a new one beyond the budget, 8192 by
  default. The app gets an immediate refusal instead of a silent loss, and
  the counter is what the node reports. DNS lookups are not counted.
- **Every flow expires.** Nothing holds a flow on the node: the app owns its
  socket, the kernel orphans and reaps it once closed, and the node keeps
  only a conntrack entry. A `ct timeout` policy per space bounds every state,
  including established-but-idle flows (one hour, not the kernel's five
  days).
- **slirp4netns stays the fallback.** It is used when the kernel path cannot
  be set up: no `cap_net_admin`, no forwarding on the node, or a refused
  move. The space then runs exactly as before, and the node reports which
  path each space uses.
- **macOS is not touched.** Spaces in the vz guest keep slirp4netns.

## Consequences

- `GET /v1/egress` reports, per space, the path (`kernel` or `slirp`), the
  budget and the connections it holds. A space nearing its budget is visible
  before it trips. The Sentinel egress-budget check reads this counter rather
  than slirp's descriptors.
- A node needs IPv4 forwarding, which sklet turns on itself (`cap_net_admin`
  is enough to write it), and a node-wide `nf_conntrack_max` sized for its
  spaces' budgets. Host setup checks the latter, like the other host
  prerequisites.
- A sklet release carries the change. Nodes take it one by one with `sklet
  upgrade`, a test node first. The restart also clears whatever slirp still
  held.
## Bench, 2026-12-22

The bench ran on sklet-demo-v1 (sklet v0.2.35), with a remote that never
closes after the client's FIN, in a netns on the node at 198.51.100.10.

- **Under slirp4netns,** the space opened and closed 300 flows. slirp went
  from 5 to 299 descriptors, with 294 node sockets in FIN-WAIT-2, and nothing
  changed four minutes later.
- **The veth move works with `cap_net_admin` only.** As the sklet user (uid
  1001), holding only `cap_net_admin`, a veth was created on the node and
  moved into the space netns. Without the capability, the same move fails
  with EPERM.
- **Forwarding needs no root.** The same user turned on the node's
  `ip_forward` and loaded the node-side nft table (masquerade, plus a drop
  to RFC1918 and IMDS).
- **The kernel path keeps nothing.** With the space routed through the veth,
  it opened and closed 40 flows to the same remote. The node held no socket.
  The app's 40 FIN-WAIT-2 sockets were orphans the kernel reaped. Three
  minutes later, the app side, the space conntrack and the node conntrack
  were back to their baseline.
- **The budget refuses at once.** With a budget of 50 (`ct count` keyed on
  the egress interface), 60 concurrent flows gave exactly 10 resets, counted
  by the rule.

## Budget raised to 8192, 2026-12-22

The first budget, 1024, copied slirp's descriptor limit, which the kernel path
does not have. On sklet-internal-v1, tornad's crawler held about 900 flows
steadily, a third of them DNS lookups, and its peaks were refused
(`connection refused` toward sites that answered a minute later). What the
budget protects is the node's conntrack table, 262144 entries with about 2200
in use: 8192 per space keeps eight full spaces under a quarter of it. DNS
leaves before the budget counts it.
