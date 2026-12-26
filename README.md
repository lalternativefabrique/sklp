<p align="center"><img src=".github/assets/banner.png" alt="sklp — From dev to prod in one space." width="100%"></p>

# sklp

**One contract from your laptop to production. No daemon, no cluster, no YAML sprawl.**

`sklp` is a single static binary that runs your repo's dev stack, CI pipelines and
production deployments from a handful of declarative files under `.sklp/`. Its
node-side twin, `sklet`, turns any Linux VM into a deployment target that
reconciles itself from Git.

Both are built from Linux primitives, not wrapped around a container engine:
user namespaces, `runc`, overlayfs, cgroups v2, netlink, WireGuard. Everything
runs rootless.

```sh
curl -fsSL https://raw.githubusercontent.com/lalternativefabrique/sklp/main/install/sklp.sh | sh
```

> **Works on your Mac.** On Apple silicon, `sklp` boots its own Linux VM on
> Virtualization.framework and runs the same spaces there: `sklp dev`,
> `sklp run` and `sklet`, with no Docker Desktop. See [macOS](#macos).

## Why

The modern dev loop is three different worlds: Docker Compose on the laptop,
a hosted CI with its own YAML dialect, and a Kubernetes cluster that needs a
team to feed it. Each world has its own notion of a service, a secret, an
image and an environment. Nothing you learn in one transfers to the next.

`sklp` collapses them into one model:

- a **service** is a container type: image, command, ports, env, readiness
- a **space** is an isolated group of services brought up and torn down as one
- a **stack** is a directory under `.sklp/<stack>/` holding the contracts for one deployable thing
- a **pipeline** is a list of steps scoped to the paths they care about

The same `deploy.yaml` runs on your machine with `sklp deploy` and on a node
with `sklet`. The same `space.yaml` that builds the CI runner builds the shell
you develop in.

## What you get

| Verb | What it does |
|---|---|
| `sklp init` | Detects your repo and your AI assistant, writes a baseline `.sklp/` and repo-tailored skills |
| `sklp init -from compose` | Translates the root `compose.yaml` / `docker-compose.yml` (+ override) into `.sklp/<stack>/dev.yaml` and lists every manual action left, also written as `# TODO(import):` comments in the file |
| `sklp init -from compose -to deploy` | Translates the same `compose.yaml` (+ `compose.prod.yaml`, never the dev override) into a production `.sklp/<stack>/deploy.yaml`: `${VAR}` kept as deploy-time secrets, reverse-proxy labels as gateway routes, a nightly `pg_dump` streamed to S3 for postgres |
| `sklp init -from k8s [-path <dirs>]` | Translates Kubernetes manifests into a production `.sklp/<stack>/deploy.yaml`: the production kustomize overlays by default (rendered with `kustomize` or `kubectl`), Ingress / traefik IngressRoute / HTTPRoute as gateway routes, CloudNativePG clusters as postgres with a nightly `pg_dump`, Service addresses rewritten to the space's |
| `sklp dev <stack>` | Supervises the local dev stack from `.sklp/<stack>/dev.yaml`: ordering, readiness, logs, one Ctrl-C to stop |
| `${mux:<svc>}` in a dev.yaml env value | Expands to `http://<svc>.<scope>.localhost:<muxPort>`, the address the host browser reaches that service at (presigned S3 URLs, OIDC redirects, e-mail links) |
| `sklp dev forward <stack> <svc>` | Opens one service port (postgres, nats…) on a free `127.0.0.1` port until Ctrl-C; HTTP services are reached at `<svc>.<scope>.localhost` |
| `sklp run <pipeline>` | Runs `.sklp/pipelines/<name>.yaml` locally in a space, only the steps whose scope the diff touches |
| `sklp space up <name>` | Builds a closed environment from `.sklp/space.yaml` (base image, toolchains, packages) and drops you in |
| `sklp deploy apply <stack>` | Applies `.sklp/<stack>/deploy.yaml` to a node, local or remote, over TLS with a bearer token |
| `sklp deploy ls / logs / exec` | Pilots a running node from your workstation. No SSH needed |
| `sklp mcp [-context <name>]` | Serves sklp to an AI agent over MCP (stdio): dev stacks, spaces, pipelines, and with `-context` that node (apply, logs, exec…); `-read-only` serves only the tools that read |
| `sklet reconcile` | On the node: polls Git, applies what it declares, rolls out, soaks, rolls back |
| `sklet upgrade` | Replaces itself from the published build, health-checks, rolls back if it does not stay up |

## How it works

`sklp` embeds an OCI runtime. There is no daemon to install and nothing runs
as root.

- **Rootless by construction.** Every space owns a user namespace carved from
  the operator's subuid range. A container's root is a subuid of its space, so
  two spaces on one host cannot see each other's files or signal each other's
  processes.
- **Real resource limits.** Each service lands in its own cgroup v2 leaf with
  `pids.max`, `memory.max` and `cpu.max` applied before the first fork.
- **Immutable images, writable overlays.** Image layers are a shared read-only
  content-addressed store. Each service gets a private overlayfs upper that is
  discarded when the image changes.
- **A network per space.** A dedicated bridge and netns, internal DNS
  (`<service>.<space>.internal`), nftables egress policy, and host exposure only
  for what the manifest declares.
- **Nodes talk over a mesh.** `sklet` nodes join a WireGuard mesh with an
  admission authority. Public ingress is one node fronting the rest, with
  per-host TLS and SNI relays.
- **Rollouts that watch themselves.** A new image is soaked before it becomes
  the pinned one; a service that does not stay healthy is rolled back to the
  previous digest.
- **Restores you can prove.** A node derives a restore space from the
  production manifest and drills it against the real backup, so a backup that
  cannot be restored is a failed check, not a surprise.

## Contracts

```yaml
# .sklp/api/deploy.yaml
version: 1
kind: deploy
name: api

services:
  postgres:
    image: postgres:17
    port: 5432
    env:
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
    volumes:
      - api-pg:/var/lib/postgresql/data
    ready:
      log: "database system is ready to accept connections"

  api:
    image: ghcr.io/acme/api:2026.10.26
    port: 8080
    depends_on: [migrate]
    resources:
      cpu: "500m"
      memory: 512M
    ready:
      http: /health

jobs:
  migrate:
    image: ghcr.io/acme/api-migrate:2026.10.26
    depends_on: [postgres]

gateway:
  routes:
    - host: api.acme.example
      service: api
```

Services are reachable by name inside the space and nowhere else. A `jobs:`
entry runs once to completion, or on a cron `schedule:`. Only a `gateway`
route puts a service on the public side, with TLS from the shared front door.

```yaml
# .sklp/pipelines/ci.yaml
version: 1
kind: pipeline
name: ci

tools:
  go: "1.26.6"

scopes:
  api: ["apps/api/**"]

steps:
  - name: test
    scope: [api]
    tools: [go]
    run: go test ./apps/api/...
```

Secrets never live in a contract. They are referenced as `${NAME}`, resolved
from an encrypted stack config or the node's sealed environment, and passed to
the process without touching disk in clear.

## Install

**Workstation** (Linux, or [macOS](#macos)):

```sh
curl -fsSL https://raw.githubusercontent.com/lalternativefabrique/sklp/main/install/sklp.sh | sh
```

**Node** (Linux VM, no root after the one-time host setup):

```sh
curl -fsSL https://raw.githubusercontent.com/lalternativefabrique/sklp/main/install/sklet.sh | sh
sudo sklet host setup
sklet apply api --space production --listen :6464
```

Then from your workstation:

```sh
sklp deploy login --context prod --server https://<node>:6464 --token <T> --ca-fingerprint <FP> --space production
sklp deploy apply api -context prod
sklp deploy logs api -f
```

Or hand it all to your agent, in its `.mcp.json`:

```json
{"mcpServers": {"sklp": {"command": "sklp", "args": ["mcp", "-context", "prod"]}}}
```

## macOS

`sklp` on a Mac is the same runtime as on Linux, in a VM it manages itself. The
binary you run stays on the Mac; every verb that needs Linux is relayed into the
guest, with your home mounted at the same path.

```sh
sklp dev web                              # your stack, at <svc>.<scope>.localhost
sklp run publish                          # build and push from an arm64 Mac, linux/amd64 included
sklp macos exec sklet apply api           # the VM is the node: a local deployment
sklp macos status                         # up, down, build
```

- **Dev stacks.** `<svc>.<scope>.localhost` works on the Mac for as long as
  `sklp dev` runs; `sklp dev forward <stack> postgres` publishes a raw TCP port.
- **Your `node_modules` stay yours.** A `run:` service installs into a volume of
  the space, so a Linux `pnpm` never rewrites the Mac's native packages.
- **Images for other architectures.** A `platform: linux/amd64` step runs through
  qemu-user in the guest. It works, and it is slow: a Go build takes minutes.
- **Memory.** The VM gets 4 GB; `SKLP_VZ_MEMORY_GB=12 sklp macos up` gives it more.

Build and push times for one small app per stack, `linux/amd64` from an Apple M4
(10 cores, 32 GB, VM on 8 vCPUs and 12 GB), emulated through qemu-user:

| Image | Stack | Time |
|---|---|---|
| `bun-hono` | Bun, Hono | 13 s |
| `node-express` | Node, Express | 16 s |
| `deno` | Deno | 18 s |
| `python-fastapi` | Python, FastAPI | 29 s |
| `python-django` | Python, Django | 30 s |
| `php-laravel` | PHP, Laravel | 38 s |
| `svelte-kit` | Node, SvelteKit | 47 s |
| `dotnet-aspnet` | C#, ASP.NET Core | 1 min 11 |
| `go-gin` | Go, Gin | 1 min 52 |
| `java-spring` | Java, Spring Boot | 1 min 52 |
| `vue-nuxt` | Node, Nuxt | 2 min 08 |
| `cpp-crow` | C++, Crow | 2 min 19 |
| `elixir-phoenix` | Elixir, Phoenix | 2 min 43 |
| `rust-axum` | Rust, Axum | 3 min 33 |
| `kotlin-ktor` | Kotlin, Ktor | 5 min 26 |
| `ruby-rails` | Ruby, Rails | 6 min 14 |

Up to three builds ran at once, with base images already pulled, so read these as
an order of magnitude rather than a benchmark. `rust-axum` builds on `rust:1-alpine`:
glibc's `rustc` crashes under qemu here. Swift (Vapor) did not finish: `swift build`
hung under qemu, so build Swift images on an amd64 machine.

**Setup, for now.** The VM needs a signed `sklp` built on the Mac, plus a guest
kernel and rootfs image, which are not published yet. Without them `sklp` relays
into [Lima](https://lima-vm.io) instead (`brew install lima`).

```sh
go generate ./space/embed/
CGO_ENABLED=1 go build -o ~/.local/bin/sklp ./cmd/sklp
codesign --force --sign - --entitlements scripts/vz.entitlements ~/.local/bin/sklp
```

Build the guest once on an arm64 Linux machine with `sudo sklp macos build`, from
a checkout, and copy `kernel` and `rootfs.img` into `~/.cache/sklp/vz`. After
that, `sklp macos build -rootfs-only` refreshes the image from the Mac. It stops
the VM and every space in it.

## Build from source

```sh
git clone https://github.com/lalternativefabrique/sklp
cd sklp
go generate ./space/embed/      # fetches and checksum-verifies the pinned runc and slirp4netns
go build -o ~/.local/bin/sklp ./cmd/sklp
go build -o ~/.local/bin/sklet ./cmd/sklet
```

`scripts/build-cli-binaries.sh` produces the static release binaries for
linux/amd64, linux/arm64 and darwin, plus `skt` at the version `scripts/skt.pin`
names. A release is a tag on `main` followed by `sklp run release`, which builds,
uploads to the dist bucket and publishes the GitHub release of that tag.

## Requirements

- Linux with cgroups v2 and user namespaces (any current Ubuntu, Debian, Fedora, Arch)
- `uidmap` (`newuidmap` / `newgidmap`) for rootless spaces
- `systemd --user` with `cpu memory pids` delegated for resource limits

`sklet host setup` configures all of this on a fresh VM. On macOS the VM carries
all of it; see [macOS](#macos).

## Status

**Early access.** `sklp` and `sklet` run the production of the
company that builds them, on a fleet of plain VMs, with no Kubernetes anywhere.
The focus now is stabilization rather than new surface: fixing what real
operation uncovers and widening coverage beyond that one fleet. The contracts
are stable; the control API and the mesh are still
evolving. Expect sharp edges in places that only one fleet has exercised, and
please report them.

## Contributing

Issues and pull requests are welcome. The code follows one rule above all:
the code is the only source of truth, so comments are rare and every
behaviour has a test. Run `go vet ./...` and `go test ./...` before opening a
PR.

## License

sklp is source-available under the [Business Source License 1.1](LICENSE).
You may use it in production, including internally within your organisation,
but you may not offer it to third parties as a hosted or embedded product that
competes with the Licensor's paid versions. Each version converts to the
Apache License 2.0 four years after its publication.

The binaries contain third-party software under other licenses, including
slirp4netns (GPL-2.0-or-later). `sklp licenses` prints them, and
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) lists them; the matching source code
is published with each release as `sklp-third-party-sources.tar`.

Contributions are accepted by pull request only, under the
[Contributor License Agreement](CLA.md). See [CONTRIBUTING.md](CONTRIBUTING.md).

To report a vulnerability, see [SECURITY.md](SECURITY.md).

For commercial licensing: sylvain@messag.eco
