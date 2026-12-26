//go:build linux

package spacenet

import "testing"

func TestTheRulesetHashIgnoresCountersButNotRules(t *testing.T) {
	listing := func(drops string) string {
		return "table ip sklp_spacenet_egress {\n\tchain forward {\n" +
			"\t\tip saddr 10.88.0.0/24 oifname \"tap0\" ip daddr @resolved accept\n" +
			"\t\tip saddr 10.88.0.0/24 oifname \"tap0\" counter packets " + drops + " bytes 4200 drop\n\t}\n}\n"
	}
	a, droppedA := normalizeForwardChain(listing("3"))
	b, droppedB := normalizeForwardChain(listing("70"))
	if a != b {
		t.Fatalf("counters moved the ruleset:\n%s\n%s", a, b)
	}
	if droppedA != 3 || droppedB != 70 {
		t.Fatalf("dropped %d and %d, want 3 and 70", droppedA, droppedB)
	}
	other, _ := normalizeForwardChain(listing("3") + "\t\tip daddr 0.0.0.0/0 accept\n")
	if other == a {
		t.Fatal("an added rule left the ruleset unchanged")
	}
}
