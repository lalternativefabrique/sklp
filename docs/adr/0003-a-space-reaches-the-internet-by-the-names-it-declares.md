# 0003 — A space reaches the Internet by the names it declares

## Context

`allow_egress` turned a space's outbound traffic into a default-deny
allowlist, but only by IPv4 address or CIDR. A supplier is a name, not an
address: an API behind a CDN or a cloud's object storage changes addresses
without notice, so a list of addresses is wrong the day it is written. And DNS
stayed open to any resolver, so a container could resolve, and leak data
through, any name it liked. A space could not show which suppliers it talks
to, only which addresses it once looked up.

## Decision

`allow_egress` also takes domains: `api.mollie.com` matches itself,
`*.scw.cloud` matches any name under `scw.cloud` but not `scw.cloud` itself.

- The space resolver enforces them. With at least one domain listed, it
  forwards only allowed names (and `.internal` names to the network
  controller); any other name gets REFUSED, is counted and logged.
- Before it replies, the resolver opens every address of the answer in the
  `resolved` nft set of the space's egress table, for the answer's TTL and at
  least five minutes. The worker's netns thread does it, like every other
  firewall change, so the client's connection never races the rule. If the
  address cannot be opened in time, the client gets SERVFAIL, never an address
  it could not reach.
- With a domain listed, a container can no longer reach port 53 outside the
  space: the space resolver is the only one. The resolver's own upstream
  queries leave from the tap address, not the bridge subnet, so the drop never
  touches them.
- The final drop counts what it refuses.
- An allowlist of CIDRs only behaves as before, DNS included.
- sklp stays neutral: it applies the list it is given. Which suppliers a
  platform accepts, and why, is the platform's decision, not the runtime's.

## Consequences

- A manifest lists the domains of its suppliers; the egress it enforces is
  the list it publishes.
- An entry that does not parse refuses the manifest, as before: a space never
  believes it filters a destination it does not.
- Two allowed names sharing an address with a forbidden one (shared hosting,
  CDN) open that address for both. Filtering by name at the connection (SNI)
  would close that gap; it is not done.
- When no host resolver is reachable from the space, the resolver falls
  back on DNS4EU's unfiltered resolvers, then on Cloudflare only if they do
  not answer (FDN, the first choice, stopped answering over UDP); a node sets
  its own with `SKLP_SPACE_DNS_FALLBACK`.
- The node answers `GET /v1/egress`: per space, the allowlist, the SHA-256 of
  the forward chain read back from the kernel (counter values stripped, so the
  hash moves only when the rules do), the packets dropped and the names the
  resolver refused. The filtering is proven by what the kernel holds, not by
  what was asked.
- Whoever reconciles deployments from Git may plug a policy into the apply
  handler (`WithPolicy`): it sees every space's `allow_egress` before the
  manifest reaches a node, and a refusal applies nothing, keeps the space on
  what it ran and records why. sklp ships no policy; which destinations are
  acceptable is the host's decision.
