package imagebuild

import "testing"

func TestExpandForShellLeavesShellVariablesToTheShell(t *testing.T) {
	declared := map[string]bool{"VERSION": true, "EMPTY": true}
	vars := Vars{"VERSION": "1.2", "EMPTY": ""}
	for in, want := range map[string]string{
		`ARCH=$(uname -m); echo "arch=${ARCH:-unknown}"`: `ARCH=$(uname -m); echo "arch=${ARCH:-unknown}"`,
		`for f in a b; do echo "item=${f:-none}"; done`:  `for f in a b; do echo "item=${f:-none}"; done`,
		`echo ${f:+set}`: `echo ${f:+set}`,
		`echo $$`:        `echo $$`,
		`echo ${VERSION:-0} ${EMPTY:-dflt} ${VERSION:+on}`: `echo 1.2 dflt on`,
		`echo ${EMPTY:+on}x`: `echo x`,
	} {
		if got := ExpandForShell(in, vars, declared); got != want {
			t.Errorf("ExpandForShell(%q) = %q, want %q", in, got, want)
		}
	}
}
