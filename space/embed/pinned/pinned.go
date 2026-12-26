// Package pinned downloads files whose sha256 is known in advance.
package pinned

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// Ensure makes path hold the content of url with the given sha256, and reports
// whether it had to download it.
func Ensure(path, url, want string, mode os.FileMode) (bool, error) {
	if ok, _ := fileMatches(path, want); ok {
		return false, nil
	}
	return true, download(url, path, want, mode)
}

// download removes its temp file on any failure, so a bad download never takes
// the place of the pinned file.
func download(url, path, want string, mode os.FileMode) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %s", url, resp.Status)
	}

	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		os.Remove(tmp)
		return fmt.Errorf("sha256 mismatch: got %s want %s", got, want)
	}
	return os.Rename(tmp, path)
}

func fileMatches(path, want string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == want, nil
}
