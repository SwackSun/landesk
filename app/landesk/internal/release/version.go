// Package release provides the common application tag used by desktop and Zero builds.
package release

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var version string

func Tag() string { return strings.TrimSpace(version) }
