//go:build nxkit_companion

package gui

import _ "embed"

//go:embed nxkit-companion.nro
var bundledCompanionNRO []byte

func init() {
	companionNRO = bundledCompanionNRO
}
