package space

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type countingFetcher struct {
	body  []byte
	calls int
}

func (f *countingFetcher) Fetch(context.Context, ocispec.Descriptor) (io.ReadCloser, error) {
	f.calls++
	return io.NopCloser(bytes.NewReader(f.body)), nil
}

func TestCacheImageConfig_StoresTheConfigOnceUnderTheManifestDigest(t *testing.T) {
	cache := t.TempDir()
	body := []byte(`{"rootfs":{"type":"layers","diff_ids":[]}}`)
	f := &countingFetcher{body: body}
	desc := ocispec.Descriptor{Digest: digest.FromBytes(body), Size: int64(len(body))}

	for i := 0; i < 2; i++ {
		if err := cacheImageConfig(context.Background(), cache, "abc", f, desc); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(cache, "configs", "abc.json"))
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("configs/abc.json = %q, %v", got, err)
	}
	if f.calls != 1 {
		t.Errorf("config fetched %d times, want 1", f.calls)
	}
}

func TestCacheImageConfig_RefusesBytesThatDoNotMatchTheDigest(t *testing.T) {
	cache := t.TempDir()
	f := &countingFetcher{body: []byte(`{"tampered":true}`)}
	desc := ocispec.Descriptor{Digest: digest.FromString("something else")}
	if err := cacheImageConfig(context.Background(), cache, "abc", f, desc); err == nil {
		t.Fatal("a config whose bytes do not match its digest was cached")
	}
	if _, err := os.Stat(filepath.Join(cache, "configs", "abc.json")); err == nil {
		t.Fatal("the mismatching config was written")
	}
}
