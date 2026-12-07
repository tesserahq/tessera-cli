// Package skills embeds the versioned Tessera agent skill shipped with this CLI,
// so `tessera skills install` always installs guidance matching the binary.
package skills

import "embed"

//go:embed tessera
var FS embed.FS
