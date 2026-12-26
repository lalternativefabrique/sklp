//go:build linux

package sklet

import (
	"context"
	"sort"

	"github.com/lalternativefabrique/sklp/space/egress"
	"github.com/lalternativefabrique/sklp/spacemanager/control"
)

type egressReporter interface {
	EgressReport() (egress.Report, bool, error)
}

// startEgressReports lets the control API answer, for every space the node
// runs, the outbound filter its network reads back from the kernel. A space
// without a network is left out; one that cannot be read says why.
func startEgressReports(reg *control.Registry) {
	control.SetEgress(func(context.Context) []control.SpaceEgress {
		names := reg.Names()
		sort.Strings(names)
		out := make([]control.SpaceEgress, 0, len(names))
		for _, name := range names {
			sup, ok := reg.Supervisor(name)
			if !ok {
				continue
			}
			r, ok := sup.(egressReporter)
			if !ok {
				continue
			}
			report, has, err := r.EgressReport()
			switch {
			case err != nil:
				out = append(out, control.SpaceEgress{Space: name, Error: err.Error()})
			case has:
				out = append(out, control.SpaceEgress{Space: name, Report: &report})
			}
		}
		return out
	})
}
