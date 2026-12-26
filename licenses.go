// Package sklp carries the license texts every distributed binary has to ship.
package sklp

import (
	_ "embed"
	"io"
)

//go:generate go run ./internal/notices/gen

//go:embed LICENSE
var license string

//go:embed THIRD_PARTY_NOTICES
var thirdPartyNotices string

// WriteLicenses prints the license of sklp, then the notices of the software
// its binaries contain.
func WriteLicenses(w io.Writer) error {
	_, err := io.WriteString(w, license+"\n"+thirdPartyNotices)
	return err
}
