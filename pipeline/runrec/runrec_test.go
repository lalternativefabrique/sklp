package runrec

import (
	"os"
	"testing"
)

func TestARunIsListedWithItsStepUntilDone(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	r := Start("/repo/shop", "publish", "/logs/ci-publish.log")
	r.Step("build web")
	got := List()
	if len(got) != 1 || got[0].Task != "publish" || got[0].Step != "build web" || got[0].PID != os.Getpid() {
		t.Fatalf("List = %+v", got)
	}
	r.Done()
	if got := List(); len(got) != 0 {
		t.Fatalf("a finished run is still listed: %+v", got)
	}
}

func TestADeadRunIsDropped(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	r := Start("/repo/shop", "publish", "")
	r.rec.PID = 1 << 30
	_ = r.write()
	if got := List(); len(got) != 0 {
		t.Fatalf("a run whose process is gone is still listed: %+v", got)
	}
}

func TestANilRunIsHarmless(t *testing.T) {
	var r *Run
	r.Step("x")
	r.Done()
}
