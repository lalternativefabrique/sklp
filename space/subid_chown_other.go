//go:build !linux

package space

var handToContainerID = func(string, int) error { return nil }
