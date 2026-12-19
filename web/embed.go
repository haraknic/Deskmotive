// Package web embeds the browser viewer and the host dashboard.
package web

import "embed"

// FS holds everything under static/.
//
//go:embed static
var FS embed.FS
