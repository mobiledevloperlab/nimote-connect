package controlplane

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/mobiledevloperlab/nimote-connect/internal/diagnostic"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestStartLoginClassifiesTransportFailuresWithoutLeakingRequestDetails(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "dns",
			err:  &net.DNSError{Name: "private-host.example", IsNotFound: true},
			want: "could not resolve the Nimote Connect control plane",
		},
		{
			name: "timeout",
			err:  timeoutError{},
			want: "timed out while reaching the Nimote Connect control plane",
		},
		{
			name: "other network failure",
			err:  errors.New("dial private-host.example: hidden detail"),
			want: "could not reach the Nimote Connect control plane",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := clientForError(test.err)
			_, err := client.StartLogin(context.Background(), Descriptor{})
			if err == nil || err.Error() != test.want {
				t.Fatalf("StartLogin() error = %v, want %q", err, test.want)
			}
			if strings.Contains(err.Error(), "private-host") || strings.Contains(err.Error(), "hidden detail") {
				t.Fatalf("StartLogin() leaked transport details: %q", err)
			}
			output := diagnostic.String(err)
			if !strings.Contains(output, "error:") || !strings.Contains(output, "help:") {
				t.Fatalf("StartLogin() diagnostic format = %q, want error and help sections", output)
			}
			if strings.Contains(output, "private-host") || strings.Contains(output, "hidden detail") {
				t.Fatalf("StartLogin() diagnostic leaked transport details: %q", output)
			}
		})
	}
}

func TestStartLoginClassifiesHTTPFailures(t *testing.T) {
	tests := []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, "Nimote Connect control plane denied the request"},
		{http.StatusNotFound, "Nimote Connect control-plane route was not found"},
		{http.StatusTooManyRequests, "Nimote Connect control plane is rate limiting requests"},
		{http.StatusServiceUnavailable, "Nimote Connect control plane is temporarily unavailable"},
	}
	for _, test := range tests {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			client := clientForResponse(test.status)
			_, err := client.StartLogin(context.Background(), Descriptor{})
			if err == nil || err.Error() != test.want {
				t.Fatalf("StartLogin() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestStartLoginClassifiesCertificateFailures(t *testing.T) {
	client := clientForError(x509.UnknownAuthorityError{})
	_, err := client.StartLogin(context.Background(), Descriptor{})
	if err == nil || err.Error() != "could not establish a trusted control-plane certificate chain" {
		t.Fatalf("StartLogin() error = %v", err)
	}
	output := diagnostic.String(err)
	if !strings.Contains(output, "system trust store") || !strings.Contains(output, "HTTPS inspection") {
		t.Fatalf("certificate diagnostic missing actionable guidance: %q", output)
	}
}

func clientForError(want error) *Client {
	return &Client{baseURL: "https://control-plane.invalid", http: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, want
	})}}
}

func clientForResponse(status int) *Client {
	return &Client{baseURL: "https://control-plane.invalid", http: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: http.NoBody, Header: make(http.Header)}, nil
	})}}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }
