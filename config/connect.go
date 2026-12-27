// Package config contains the default deployment configuration shipped with Connect.
package config

import (
	_ "embed"
	"strings"
)

//go:embed control-plane-url.txt
var controlPlaneURL string

//go:embed derp-map.json
var derpMap string

// DefaultControlPlane returns the release control plane associated with the
// bundled DERP Map. Custom deployments supply their own Map.
func DefaultControlPlane() string {
	return strings.TrimSpace(controlPlaneURL)
}

// DefaultDERPMap returns the bundled release Map as a copy.
func DefaultDERPMap() []byte {
	return []byte(derpMap)
}
