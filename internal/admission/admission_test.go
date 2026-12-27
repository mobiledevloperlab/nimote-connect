package admission

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"tailscale.com/types/key"
	"testing"
	"time"
)

func TestFailClosedAdmission(t *testing.T) {
	for _, mode := range []string{"allow", "deny", "error", "malformed", "redirect", "unavailable", "untrusted-tls", "trailing"} {
		t.Run(mode, func(t *testing.T) {
			secret := strings.Repeat("s", 32)
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+secret {
					t.Error("missing trusted adapter credential")
				}
				switch mode {
				case "allow":
					w.Write([]byte(`{"Allow":true}`))
				case "untrusted-tls":
					w.Write([]byte(`{"Allow":true}`))
				case "trailing":
					w.Write([]byte(`{"Allow":true}{}`))
				case "deny":
					w.Write([]byte(`{"Allow":false}`))
				case "error":
					w.WriteHeader(500)
				case "redirect":
					w.Header().Set("Location", "http://127.0.0.1:1")
					w.WriteHeader(307)
				default:
					w.Write([]byte(`invalid`))
				}
			}))
			defer upstream.Close()
			h, err := New(upstream.URL, secret)
			if err != nil {
				t.Fatal(err)
			}
			if mode != "untrusted-tls" {
				h.client.Transport = upstream.Client().Transport
			} // trusted local test CA, no TLS bypass
			if mode == "unavailable" {
				upstream.Close()
			}
			request := httptest.NewRequest("POST", "/admit", strings.NewReader(`{"NodePublic":"`+key.NewNode().Public().String()+`","Source":"127.0.0.1"}`))
			request.RemoteAddr = "127.0.0.1:1234"
			response := httptest.NewRecorder()
			h.ServeHTTP(response, request)
			allowed := strings.Contains(response.Body.String(), `"Allow":true`)
			if allowed != (mode == "allow") {
				t.Fatalf("unexpected admission decision %s", response.Body.String())
			}
		})
	}
}
func TestRejectPublicListenerAndCallback(t *testing.T) {
	if ListenAddress("0.0.0.0:8317") == nil {
		t.Fatal("public listener accepted")
	}
	h, _ := New("https://example.invalid/admit", strings.Repeat("x", 32))
	r := httptest.NewRequest("POST", "/admit", strings.NewReader(`{}`))
	r.RemoteAddr = "192.0.2.1:42"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("public callback accepted")
	}
}

func TestAdmissionBoundsMalformedRequestsAndConcurrency(t *testing.T) {
	h, _ := New("https://example.invalid/admit", strings.Repeat("x", 32))
	for _, body := range []string{`{}`, `{"NodePublic":"bad"}`, `{"NodePublic":"` + key.NewNode().Public().String() + `","uid":"forged"}`, strings.Repeat("x", 4097)} {
		r := httptest.NewRequest("POST", "/admit", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("bad input status %d", w.Code)
		}
	}
	for i := 0; i < cap(h.slots); i++ {
		h.slots <- struct{}{}
	}
	r := httptest.NewRequest("POST", "/admit", strings.NewReader(`{}`))
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatal("concurrency limit bypassed")
	}
	h.limiter.AllowN(time.Now(), h.limiter.Burst())
	// Drain any remaining tokens after the preceding requests.
	for h.limiter.Allow() {
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 429 {
		t.Fatal("rate limit bypassed")
	}
}

func TestRegionalFallbackDoesNotOverrideDenial(t *testing.T) {
	for _, tc := range []struct {
		status   int
		body     string
		fallback bool
	}{
		{503, "", true},
		{403, "", false},
		{200, `{"Allow":false}`, false},
		{200, `{"Allow":`, false},
	} {
		t.Run(http.StatusText(tc.status)+tc.body, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/primary" {
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.body)
					return
				}
				calls.Add(1)
				io.WriteString(w, `{"Allow":true}`)
			}))
			defer server.Close()
			h, err := New(server.URL+"/primary,"+server.URL+"/backup", strings.Repeat("s", 32))
			if err != nil {
				t.Fatal(err)
			}
			h.client.Transport = server.Client().Transport
			r := httptest.NewRequest("POST", "/admit", strings.NewReader(`{"NodePublic":"`+key.NewNode().Public().String()+`"}`))
			r.RemoteAddr = "127.0.0.1:1234"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if (calls.Load() == 1) != tc.fallback || strings.Contains(w.Body.String(), `"Allow":true`) != tc.fallback {
				t.Fatalf("unexpected backup calls %d or decision %s", calls.Load(), w.Body.String())
			}
		})
	}
}
