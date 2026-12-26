package spacemanager

import "github.com/lalternativefabrique/sklp/space/egress"

func normalizeAllowEgress(entries []string) ([]string, error) {
	return egress.Normalize(entries)
}
