// Package buildinfo exposes the release version to the CLI and device reporter.
package buildinfo

import (
	_ "embed"
	"strings"
)

//go:embed release-version.txt
var releaseVersion string

// Version is set by the release build.
var Version string

func init() {
	if Version == "" {
		Version = strings.TrimSpace(releaseVersion) + "-dev"
	}
}
