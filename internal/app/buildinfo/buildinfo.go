package buildinfo

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var releaseVersion string

var (
	Version   = strings.TrimSpace(releaseVersion)
	Revision  = "unknown"
	BuildTime = "unknown"
)
