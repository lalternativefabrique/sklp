package runnerbuild

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestASecondBuilderWaitsForTheFirstAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	release, err := lockAcrossProcesses(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := lockAcrossProcesses(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second builder got %v while the first held the build", err)
	}
	release()
	again, err := lockAcrossProcesses(context.Background(), dir)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	again()
}
