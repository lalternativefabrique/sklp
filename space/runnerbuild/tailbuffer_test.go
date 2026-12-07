package runnerbuild

import (
	"strings"
	"testing"
)

// A build that fails deep in a long log must still surface its ending: the
// point of the tail is that "exit status 2" alone names no cause.
func TestTailBufferKeepsTheEnd(t *testing.T) {
	tb := &tailBuffer{max: 10}
	for _, chunk := range []string{"aaaaa", "bbbbb", "ccccc"} {
		if _, err := tb.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if got := tb.String(); got != "bbbbbccccc" {
		t.Fatalf("got %q, want the last 10 bytes", got)
	}
}

func TestTailBufferShorterThanMaxIsKeptWhole(t *testing.T) {
	tb := &tailBuffer{max: 100}
	_, _ = tb.Write([]byte("  go: module lookup disabled  \n"))
	if got := tb.String(); got != "go: module lookup disabled" {
		t.Fatalf("got %q", got)
	}
}

func TestTailBufferEmptyStaysEmpty(t *testing.T) {
	tb := &tailBuffer{max: 10}
	if tb.String() != "" {
		t.Fatal("an unwritten buffer must not add noise to the error")
	}
}

func TestFailureDetailLeadsWithTheLastLine(t *testing.T) {
	tb := &tailBuffer{max: 4000}
	_, _ = tb.Write([]byte("Installing: shadow\ncleaning photon\nDone.\nchown: bad group 'app'\n"))
	want := "chown: bad group 'app'\nInstalling: shadow\ncleaning photon\nDone."
	if got := tb.failureDetail(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFailureDetailDropsTheCutLineAndKeepsWholeOnes(t *testing.T) {
	tb := &tailBuffer{max: 40}
	_, _ = tb.Write([]byte("cracklib  aarch64  68.54k    26.38k\nline two\nERR_PNPM_IGNORED_BUILDS\n"))
	if got := tb.failureDetail(); got != "ERR_PNPM_IGNORED_BUILDS\nline two" {
		t.Fatalf("got %q", got)
	}
}

func TestFailureDetailKeepsALimitedContext(t *testing.T) {
	tb := &tailBuffer{max: 4000}
	for i := 0; i < 40; i++ {
		_, _ = tb.Write([]byte("noise\n"))
	}
	_, _ = tb.Write([]byte("boom\n"))
	got := tb.failureDetail()
	if n := len(strings.Split(got, "\n")); n != failureContextLines+1 {
		t.Fatalf("got %d lines, want %d", n, failureContextLines+1)
	}
	if !strings.HasPrefix(got, "boom\n") {
		t.Fatalf("got %q", got)
	}
}

func TestFailureDetailOfASingleLine(t *testing.T) {
	tb := &tailBuffer{max: 4000}
	_, _ = tb.Write([]byte("  first-run-fails  \n"))
	if got := tb.failureDetail(); got != "first-run-fails" {
		t.Fatalf("got %q", got)
	}
}
