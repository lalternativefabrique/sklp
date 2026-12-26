package meta

// Source is one source archive behind an embedded helper binary. slirp4netns
// (GPL-2.0-or-later) and the LGPL libraries linked statically into the helpers
// may only be redistributed with it.
type Source struct {
	Name     string // file name inside the published source archive
	Title    string
	License  string // SPDX expression
	For      string // helper binary it is part of
	URL      string
	SHA256   string
	Licenses []string // licence texts, relative to the archive's top directory
}

const (
	launchpad  = "https://launchpad.net/ubuntu/+archive/primary/+sourcefiles/"
	debianSnap = "https://snapshot.debian.org/archive/debian/20260303T083636Z/pool/main/g/glibc/"
	forSlirp   = "slirp4netns " + SlirpVersion
	forRunc    = "runc " + RuncVersion
)

// Sources must change with RuncVersion and SlirpVersion. The slirp4netns
// release is linked against Ubuntu jammy packages as of 2026-05-09, the runc
// one against Debian trixie as of 2026-04-02.
var Sources = []Source{
	{
		Name: "slirp4netns-1.3.4.tar.gz", Title: "slirp4netns 1.3.4", License: "GPL-2.0-or-later", For: forSlirp,
		URL:      "https://github.com/rootless-containers/slirp4netns/archive/refs/tags/v1.3.4.tar.gz",
		SHA256:   "c8e445deded09c5e777af3c599f808b3d0cbfeab482d9e76746df0926234200d",
		Licenses: []string{"COPYING", "vendor/parson/LICENSE"},
	},
	{
		Name: "libslirp-4.9.2.tar.gz", Title: "libslirp 4.9.2", License: "BSD-3-Clause", For: forSlirp,
		URL:      "https://gitlab.freedesktop.org/slirp/libslirp/-/archive/v4.9.2/libslirp-v4.9.2.tar.gz",
		SHA256:   "fb3c0d3db56174016c96803882378e262e5b59a7bd38feb107d915a79aad5288",
		Licenses: []string{"COPYRIGHT"},
	},
	{
		Name: "glib2.0_2.72.4.orig.tar.xz", Title: "GLib 2.72.4", License: "LGPL-2.1-or-later", For: forSlirp,
		URL:      launchpad + "glib2.0/2.72.4-0ubuntu2.9/glib2.0_2.72.4.orig.tar.xz",
		SHA256:   "8848aba518ba2f4217d144307a1d6cb9afcc92b54e5c13ac1f8c4d4608e96f0e",
		Licenses: []string{"COPYING"},
	},
	{
		Name: "glib2.0_2.72.4-0ubuntu2.9.debian.tar.xz", Title: "GLib 2.72.4, Ubuntu packaging", License: "LGPL-2.1-or-later", For: forSlirp,
		URL:    launchpad + "glib2.0/2.72.4-0ubuntu2.9/glib2.0_2.72.4-0ubuntu2.9.debian.tar.xz",
		SHA256: "0af196e7038e4f8f829dae0847fadc3213c0689a449d1e0f60ec2f44804645f1",
	},
	{
		Name: "libcap2_2.44.orig.tar.xz", Title: "libcap 2.44", License: "BSD-3-Clause OR GPL-2.0-only", For: forSlirp,
		URL:      launchpad + "libcap2/1:2.44-1ubuntu0.22.04.3/libcap2_2.44.orig.tar.xz",
		SHA256:   "92188359cd5be86e8e5bd3f6483ac6ce582264f912398937ef763def2205c8e1",
		Licenses: []string{"License"},
	},
	{
		Name: "libcap2_2.44-1ubuntu0.22.04.3.debian.tar.xz", Title: "libcap 2.44, Ubuntu packaging", License: "BSD-3-Clause OR GPL-2.0-only", For: forSlirp,
		URL:    launchpad + "libcap2/1:2.44-1ubuntu0.22.04.3/libcap2_2.44-1ubuntu0.22.04.3.debian.tar.xz",
		SHA256: "6a6435b74e9b2ec65eb1ee2b7958c37777fe005312feac37d84f4167521d135a",
	},
	{
		Name: "libseccomp_2.5.3.orig.tar.gz", Title: "libseccomp 2.5.3", License: "LGPL-2.1-only", For: forSlirp,
		URL:      launchpad + "libseccomp/2.5.3-2ubuntu3~22.04.1/libseccomp_2.5.3.orig.tar.gz",
		SHA256:   "59065c8733364725e9721ba48c3a99bbc52af921daf48df4b1e012fbc7b10a76",
		Licenses: []string{"LICENSE"},
	},
	{
		Name: "libseccomp_2.5.3-2ubuntu3~22.04.1.debian.tar.xz", Title: "libseccomp 2.5.3, Ubuntu packaging", License: "LGPL-2.1-only", For: forSlirp,
		URL:    launchpad + "libseccomp/2.5.3-2ubuntu3~22.04.1/libseccomp_2.5.3-2ubuntu3~22.04.1.debian.tar.xz",
		SHA256: "cd582c847ced99c97f487b3f4a851bc1f2bed9065f90729d90dc8721b6dc483e",
	},
	{
		Name: "glibc_2.35.orig.tar.xz", Title: "GNU C Library 2.35", License: "LGPL-2.1-or-later", For: forSlirp,
		URL:      launchpad + "glibc/2.35-0ubuntu3.13/glibc_2.35.orig.tar.xz",
		SHA256:   "5123732f6b67ccd319305efd399971d58592122bcc2a6518a1bd2510dd0cf52e",
		Licenses: []string{"COPYING.LIB", "LICENSES"},
	},
	{
		Name: "glibc_2.35-0ubuntu3.13.debian.tar.xz", Title: "GNU C Library 2.35, Ubuntu packaging", License: "LGPL-2.1-or-later", For: forSlirp,
		URL:    launchpad + "glibc/2.35-0ubuntu3.13/glibc_2.35-0ubuntu3.13.debian.tar.xz",
		SHA256: "28173285cf885df068374baf9b513ede397988ea3f93a1377f0268fe257a62f4",
	},
	{
		Name: "runc-1.4.2.tar.xz", Title: "runc 1.4.2 and its vendored modules", License: "Apache-2.0", For: forRunc,
		URL:      "https://github.com/opencontainers/runc/releases/download/v1.4.2/runc.tar.xz",
		SHA256:   "cc7b4630a2940cc844f01da81765a3fe6713ceb7f0dbf287f6b20fd89f55d05f",
		Licenses: []string{"NOTICE", "LICENSE", "vendor/"},
	},
	{
		Name: "libseccomp-2.6.0.tar.gz", Title: "libseccomp 2.6.0", License: "LGPL-2.1-only", For: forRunc,
		URL:      "https://github.com/opencontainers/runc/releases/download/v1.4.2/libseccomp-2.6.0.tar.gz",
		SHA256:   "83b6085232d1588c379dc9b9cae47bb37407cf262e6e74993c61ba72d2a784dc",
		Licenses: []string{"LICENSE"},
	},
	{
		Name: "glibc_2.41.orig.tar.xz", Title: "GNU C Library 2.41", License: "LGPL-2.1-or-later", For: forRunc,
		URL:      debianSnap + "glibc_2.41.orig.tar.xz",
		SHA256:   "f24aa441021121a79266f0d75242706cab8843a47901fefe74527491807f1998",
		Licenses: []string{"COPYING.LIB", "LICENSES"},
	},
	{
		Name: "glibc_2.41-12+deb13u2.debian.tar.xz", Title: "GNU C Library 2.41, Debian packaging", License: "LGPL-2.1-or-later", For: forRunc,
		URL:    debianSnap + "glibc_2.41-12%2Bdeb13u2.debian.tar.xz",
		SHA256: "30370dc7ebf973c51465b924d3f1637a0177708aa2bf05bf295ab1427fb8813a",
	},
}
