//go:build !linux

package space

type runcState struct {
	pid    int
	bundle string
}

func readRuncState(runcRoot, id string) (runcState, bool) { return runcState{}, false }

func listRuncStates(runcRoot string) ([]string, bool) { return nil, false }

func (s runcState) status() string { return "" }
