// Package web bundles the UI for standalone and container builds.
package web

import "embed"

//go:embed templates/*.tmpl static
var Files embed.FS
