package pinned

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

const helloSHA256 = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

func TestEnsure(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "asset")

	if _, err := Ensure(path, srv.URL, "0000", 0o644); err == nil {
		t.Fatal("a mismatched hash must error")
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 0 {
		t.Fatalf("a rejected download left %v behind", left)
	}

	if fetched, err := Ensure(path, srv.URL, helloSHA256, 0o644); err != nil || !fetched {
		t.Fatalf("Ensure = %v, %v; want a download", fetched, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "hello" {
		t.Fatalf("content = %q", got)
	}

	if fetched, err := Ensure(path, srv.URL, helloSHA256, 0o644); err != nil || fetched {
		t.Fatalf("Ensure on a present file = %v, %v; want no download", fetched, err)
	}
	if hits != 2 {
		t.Fatalf("server hit %d times, want 2", hits)
	}
}

func TestEnsureConcurrently(t *testing.T) {
	const runs = 8
	var arrived sync.WaitGroup
	arrived.Add(runs)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived.Done()
		arrived.Wait()
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "asset")

	var done sync.WaitGroup
	for range runs {
		done.Add(1)
		go func() {
			defer done.Done()
			if _, err := Ensure(path, srv.URL, helloSHA256, 0o755); err != nil {
				t.Error(err)
			}
		}()
	}
	done.Wait()

	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want 0755", st.Mode().Perm())
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("temp files left behind: %v", left)
	}
}
