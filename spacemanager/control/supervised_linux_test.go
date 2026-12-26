//go:build linux

package control

import "testing"

func TestASecondSupervisorSeesTheSpaceTaken(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if SupervisedElsewhere("bench") {
		t.Fatal("a space nobody supervises is reported taken")
	}
	ln, _, err := Listen("bench")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Listen("bench"); err == nil {
		t.Fatal("a second supervisor claimed a held socket")
	}
	if !SupervisedElsewhere("bench") {
		t.Fatal("a held space is not reported taken")
	}
	ln.Close()
	if SupervisedElsewhere("bench") {
		t.Fatal("a released space is still reported taken")
	}
	ln, _, err = Listen("bench")
	if err != nil {
		t.Fatalf("the space cannot be claimed again after its supervisor left: %v", err)
	}
	ln.Close()
}
