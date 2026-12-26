//go:build linux

package spacenet

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/lalternativefabrique/sklp/space/egress"
)

var counterValues = regexp.MustCompile(`counter packets (\d+) bytes \d+`)

// normalizeForwardChain strips what changes while the filter does not: the
// counters' values. What is left is the ruleset as applied, so its hash only
// moves when the filter itself does.
func normalizeForwardChain(listing string) (ruleset string, dropped uint64) {
	for _, m := range counterValues.FindAllStringSubmatch(listing, -1) {
		n, _ := strconv.ParseUint(m[1], 10, 64)
		dropped += n
	}
	return counterValues.ReplaceAllString(listing, "counter"), dropped
}

// egressReport runs inside the worker: it reads the space's outbound filter
// back from the kernel, not from what was asked, so the report shows what
// actually applies. No forward chain means egress is open.
func egressReport(policy *egressPolicy) reply {
	r := reply{OK: true}
	if policy != nil {
		r.Refused = policy.refused.Load()
		r.Names = policy.askedNames()
	}
	out, err := exec.Command("nft", "list", "chain", "ip", egressTable, "forward").Output()
	if err != nil {
		return r
	}
	ruleset, dropped := normalizeForwardChain(string(out))
	sum := sha256.Sum256([]byte(ruleset))
	r.Ruleset, r.Dropped = hex.EncodeToString(sum[:]), dropped
	return r
}

// EgressReport asks the worker for the filter it holds.
func (c *SpaceNet) EgressReport() (egress.Report, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return egress.Report{}, fmt.Errorf("spacenet: %q is closed", c.name)
	}
	rep, err := c.send(command{Op: "egressReport"})
	if err != nil {
		return egress.Report{}, err
	}
	if !rep.OK {
		return egress.Report{}, fmt.Errorf("spacenet: egress report: %s", rep.Error)
	}
	path, flows, budget := egressPathSlirp, 0, 0
	if ip := c.egressLink.spaceIP(); ip != nil {
		path, budget = egressPathKernel, DefaultFlowBudget
		if n, ferr := kernelFlows(ip); ferr == nil {
			flows = n
		}
	}
	open, limit := 0, 0
	if c.slirpPID != 0 {
		if open, limit, err = openFiles(c.slirpPID); err != nil {
			open, limit = 0, 0
		}
	}
	return egress.Report{
		Allow:          append([]string{}, c.allowEgress...),
		Filtering:      rep.Ruleset != "",
		RulesetSHA256:  rep.Ruleset,
		DroppedPackets: rep.Dropped,
		RefusedNames:   rep.Refused,
		Names:          rep.Names,
		ObservedAt:     time.Now().UTC(),
		OpenFiles:      open,
		OpenFilesLimit: limit,
		Path:           path,
		Flows:          flows,
		FlowBudget:     budget,
	}, nil
}
