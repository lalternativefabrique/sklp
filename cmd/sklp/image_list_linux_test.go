//go:build linux

package main

import (
	"testing"
	"time"

	"github.com/lalternativefabrique/sklp/space"
)

func TestParseAge(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 0, "7d": 7 * 24 * time.Hour, "36h": 36 * time.Hour} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"d", "-3d", "soon"} {
		if _, err := parseAge(bad); err == nil {
			t.Errorf("parseAge(%q) must fail", bad)
		}
	}
}

func TestMatchImages_ByIdPrefixOrExactTag(t *testing.T) {
	imgs := []space.CachedImage{
		{Store: space.StorePublish, Digest: "0f49f331d921aa", Refs: []string{"alpine:3.24"}},
		{Store: space.StoreRuntime, Digest: "1234567890ab", Refs: []string{"postgres:16-alpine"}},
	}
	if got := matchImages(imgs, "0f49f3"); len(got) != 1 || got[0].Digest != "0f49f331d921aa" {
		t.Errorf("id prefix: %+v", got)
	}
	if got := matchImages(imgs, "postgres:16-alpine"); len(got) != 1 {
		t.Errorf("tag: %+v", got)
	}
	if got := matchImages(imgs, "0f4"); len(got) != 0 {
		t.Errorf("a prefix under 6 characters must not match: %+v", got)
	}
	if got := matchImages(imgs, "postgres"); len(got) != 0 {
		t.Errorf("a partial tag must not match: %+v", got)
	}
}
