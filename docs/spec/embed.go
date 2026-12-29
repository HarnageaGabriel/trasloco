// Package spec embeds the specifications that the binary executes.
package spec

import _ "embed" // go:embed

// ModernizeADO holds modernize-ado.md, the source of the catalog test vectors.
//
//go:embed modernize-ado.md
var ModernizeADO []byte
