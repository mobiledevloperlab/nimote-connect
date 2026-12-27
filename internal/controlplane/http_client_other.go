//go:build !darwin

package controlplane

import "net/http"

func newHTTPClient(_ string) *http.Client {
	return &http.Client{Timeout: requestTimeout}
}
