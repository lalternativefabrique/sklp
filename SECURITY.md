# Security policy

## Reporting a vulnerability

Please do not open a public issue for a vulnerability. Write to
sylvain@messag.eco with "sklp security" in the subject, and include:

- the output of `sklp version` or `sklet version`;
- the host (distribution, kernel, architecture);
- what an attacker can do, and the steps to reproduce it.

You will get an answer from the maintainer, who will tell you when a fix is
released. Please keep the report private until then. Reporters are credited in
the release notes unless they prefer not to be.

## Supported versions

Fixes go into the latest release only. Update with the installer, or with
`sklet upgrade` on a node.

## Embedded software

sklp and sklet embed runc and slirp4netns. If a vulnerability is in one of
them, report it to that project first; write to us as well if sklp has to ship
a new version. `sklp licenses` prints the embedded versions.
