// Package web holds the control plane's built web app, which the server
// serves at /.
package web

import "embed"

// Dist is the built web app: index.html and assets/ under dist/.
//
//go:embed all:dist
var Dist embed.FS
