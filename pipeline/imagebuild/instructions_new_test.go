package imagebuild

import (
	"reflect"
	"testing"
	"time"
)

func TestParse_AcceptsLabelHealthcheckAndScratch(t *testing.T) {
	df, err := Parse("FROM scratch\nLABEL a=b\nHEALTHCHECK NONE\n")
	if err != nil {
		t.Fatal(err)
	}
	if df.Stages[0].BaseImage != "scratch" || len(df.Stages[0].Instructions) != 2 {
		t.Fatalf("parsed %+v", df.Stages[0])
	}
}

func TestParseHealthcheck(t *testing.T) {
	cases := map[string]Healthcheck{
		"NONE":                         {Test: []string{"NONE"}},
		"CMD curl -f localhost/health": {Test: []string{"CMD-SHELL", "curl -f localhost/health"}},
		`--interval=30s --timeout=3s --start-period=5s --retries=3 CMD ["wget","-q","-O-","http://x"]`: {
			Test: []string{"CMD", "wget", "-q", "-O-", "http://x"}, Interval: 30 * time.Second, Timeout: 3 * time.Second, StartPeriod: 5 * time.Second, Retries: 3,
		},
	}
	for in, want := range cases {
		got, err := ParseHealthcheck(in)
		if err != nil || !reflect.DeepEqual(*got, want) {
			t.Errorf("%s -> %+v %v, want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "CMD", "--interval=x CMD true", "--bogus=1 CMD true", "true"} {
		if _, err := ParseHealthcheck(bad); err == nil {
			t.Errorf("HEALTHCHECK %q must fail", bad)
		}
	}
}

func TestParseRun_CacheMounts(t *testing.T) {
	r, err := ParseRun("--mount=type=cache,target=/root/.cargo/registry --mount=type=cache,id=pip,target=/root/.cache/pip,sharing=locked --mount=type=secret,id=tok cargo build")
	if err != nil {
		t.Fatal(err)
	}
	want := []CacheMount{{ID: "/root/.cargo/registry", Target: "/root/.cargo/registry", Mode: 0o755}, {ID: "pip", Target: "/root/.cache/pip", Mode: 0o755}}
	if !reflect.DeepEqual(r.Caches, want) || len(r.Secrets) != 1 || r.Cmd != "cargo build" {
		t.Fatalf("parsed %+v", r)
	}
	if _, err := ParseRun("--mount=type=tmpfs,target=/x true"); err == nil {
		t.Error("a tmpfs mount is not supported and must fail")
	}
	if _, err := ParseRun("--mount=type=cache,id=x true"); err == nil {
		t.Error("a cache mount without target must fail")
	}
}

func TestParseRun_CacheMountOwner(t *testing.T) {
	r, err := ParseRun("--mount=type=cache,target=/home/node/.npm,uid=1000,gid=1000,mode=0700 npm ci")
	if err != nil {
		t.Fatal(err)
	}
	want := []CacheMount{{ID: "/home/node/.npm", Target: "/home/node/.npm", UID: 1000, GID: 1000, Mode: 0o700}}
	if !reflect.DeepEqual(r.Caches, want) {
		t.Fatalf("parsed %+v, want %+v", r.Caches, want)
	}
	for _, bad := range []string{"uid=node", "gid=-1", "mode=0999", "mode=17777"} {
		if _, err := ParseRun("--mount=type=cache,target=/c," + bad + " true"); err == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
}

func TestParseRun_BindMounts(t *testing.T) {
	r, err := ParseRun("--mount=type=bind,source=script.sh,target=/mnt/s.sh --mount=target=/src,from=build,rw sh /mnt/s.sh")
	if err != nil {
		t.Fatal(err)
	}
	want := []BindMount{{Source: "script.sh", Target: "/mnt/s.sh"}, {Source: ".", Target: "/src", From: "build", ReadWrite: true}}
	if !reflect.DeepEqual(r.Binds, want) || r.Cmd != "sh /mnt/s.sh" {
		t.Fatalf("parsed %+v", r)
	}
	if _, err := ParseRun("--mount=type=bind,source=x true"); err == nil {
		t.Error("a bind mount without target must fail")
	}
}
