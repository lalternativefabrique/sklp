//go:build !unix

package pipeline

func lockToolInstall(string, string, string) (func(), error) { return func() {}, nil }
