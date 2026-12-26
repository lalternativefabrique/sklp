# Embedded OCI helper binaries

The embedded runtime shells out to two external
binaries: **runc** (container lifecycle) and **slirp4netns** (rootless egress).
To make a built `sklp` self-contained, these are baked in via `//go:embed` and
extracted to the runtime cache at first use — nothing is required on `$PATH`.

## The binaries are generated build inputs

`runc` and `slirp4netns` are gitignored generated files under `bin/`. They may
exist in a developer workspace after `go generate`, but they are not source
artifacts and must not be committed. The generated files are checksum-verified when fetched
and the embedded bytes are checked again against the pinned hashes at extraction
time, so a stale or locally replaced helper fails loudly instead of being used.

## Regenerate (before building a binary that ships them)

```bash
go generate ./space/embed/   # or: ./space/embed/fetch.sh
```

This runs `gen/main.go`, which downloads each asset in `versions.go` and
verifies it against its pinned sha256 (idempotent — skips files already on
disk with the right hash).

The package always compiles: `bin/placeholder` is committed so `//go:embed bin`
has a target. A binary built without the generate step fails at first use with
`embedded binary "runc" is empty`; run the generate step, then rebuild.

## Pinned versions

| Binary       | Version  | Assets                                        |
|--------------|----------|-----------------------------------------------|
| runc         | v1.4.2   | `runc.amd64`, `runc.arm64`                    |
| slirp4netns  | v1.3.4   | `slirp4netns-x86_64`, `slirp4netns-aarch64`   |

Hashes live in `meta/meta.go`.

## Build flow

Any build that ships `sklp` or `sklet` runs `go generate ./space/embed/`
first. Importing this module as a library needs nothing.

## Changing a version

slirp4netns is GPL-2.0-or-later and both helpers contain LGPL libraries, so
their source code is published with every release. When a version changes in
`meta/meta.go`, update `meta/sources.go` with the libraries that release was
linked against, then run `go generate .` at the root to refresh
`THIRD_PARTY_NOTICES`.
