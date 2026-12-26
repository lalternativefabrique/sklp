//go:build linux

package control

import (
	"context"
	"net/http"
	"sync"
)

// EgressSource reports every space's outbound filter on the node.
type EgressSource func(ctx context.Context) []SpaceEgress

var (
	egressMu  sync.RWMutex
	egressSrc EgressSource
)

func SetEgress(src EgressSource) {
	egressMu.Lock()
	defer egressMu.Unlock()
	egressSrc = src
}

func serveEgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "egress: GET required", http.StatusMethodNotAllowed)
		return
	}
	egressMu.RLock()
	src := egressSrc
	egressMu.RUnlock()
	if src == nil {
		http.Error(w, "egress: this node reports no space filter", http.StatusNotImplemented)
		return
	}
	writeJSON(w, EgressResponse{Node: NodeName(), Spaces: src(r.Context())})
}
