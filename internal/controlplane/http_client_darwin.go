//go:build darwin

package controlplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
)

var (
	darwinRootsOnce sync.Once
	darwinRoots     *x509.CertPool
)

// newHTTPClient starts with Go's system pool, then merges certificates from
// macOS Keychain. The latter matters for statically cross-compiled binaries,
// which do not use the native Security framework through cgo.
func newHTTPClient(serverName string) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: macOSSystemRoots(), ServerName: serverName}
	transport.DialContext = macOSSystemDialContext
	return &http.Client{Timeout: requestTimeout, Transport: transport}
}

// macOSSystemDialContext prefers addresses from dscacheutil, which follows the
// same resolver policy as macOS system tools. It preserves the request host for
// TLS SNI and certificate verification, and falls back to Go's dialer if the
// system resolver has no usable result.
func macOSSystemDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return dialer.DialContext(ctx, network, address)
	}
	for _, ip := range macOSSystemAddresses(host) {
		connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return connection, nil
		}
	}
	return dialer.DialContext(ctx, network, address)
}

func macOSSystemAddresses(host string) []net.IP {
	output, err := exec.Command("/usr/bin/dscacheutil", "-q", "host", "-a", "name", host).Output()
	if err != nil {
		return nil
	}
	var ipv4, ipv6 []net.IP
	for _, line := range strings.Split(string(output), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(key) != "ip_address" {
			continue
		}
		if ip := net.ParseIP(strings.TrimSpace(value)); ip != nil {
			if ip.To4() != nil {
				ipv4 = append(ipv4, ip)
			} else {
				ipv6 = append(ipv6, ip)
			}
		}
	}
	return append(ipv4, ipv6...)
}

func macOSSystemRoots() *x509.CertPool {
	darwinRootsOnce.Do(func() {
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		for _, keychain := range []string{
			"/System/Library/Keychains/SystemRootCertificates.keychain",
			"/Library/Keychains/System.keychain",
		} {
			output, err := exec.Command("/usr/bin/security", "find-certificate", "-a", "-p", keychain).Output()
			if err == nil {
				roots.AppendCertsFromPEM(output)
			}
		}
		darwinRoots = roots
	})
	return darwinRoots
}
