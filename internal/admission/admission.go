// Package admission adapts official derper's loopback callback to the trusted
// Firebase handler. It never grants on an upstream error and never caches Allow.
package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/time/rate"
	"tailscale.com/types/key"
)

type Handler struct {
	endpoints []string
	secret    string
	client    *http.Client
	slots     chan struct{}
	limiter   *rate.Limiter
}

func New(endpoint, secret string) (*Handler, error) {
	endpoints := strings.Split(endpoint, ",")
	if len(endpoints) > 3 || len(secret) < 32 {
		return nil, errors.New("invalid admission configuration")
	}
	for _, raw := range endpoints {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("HTTPS admission endpoint required")
		}
	}
	return &Handler{endpoints: endpoints, secret: secret, client: &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, slots: make(chan struct{}, 16), limiter: rate.NewLimiter(20, 40)}, nil
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	deny := func(code int) { w.WriteHeader(code); _, _ = io.WriteString(w, `{"Allow":false}`) }
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		deny(403)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/admit" {
		deny(404)
		return
	}
	if !h.limiter.Allow() {
		deny(429)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		deny(503)
		return
	}
	var body struct {
		NodePublic string
		Source     string
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		deny(400)
		return
	}
	var public key.NodePublic
	if public.UnmarshalText([]byte(body.NodePublic)) != nil || public.IsZero() {
		deny(400)
		return
	}
	payload, _ := json.Marshal(map[string]string{"NodePublic": public.String()})
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	for i, endpoint := range h.endpoints {
		if ctx.Err() != nil {
			break
		}
		deadline, _ := ctx.Deadline()
		attempt, stop := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(h.endpoints)-i))
		allow, retry := h.check(attempt, endpoint, payload)
		stop()
		if retry {
			continue
		}
		_ = json.NewEncoder(w).Encode(struct{ Allow bool }{allow})
		return
	}
	log.Print("DERP admission: upstream unavailable")
	deny(503)
}

func (h *Handler) check(ctx context.Context, endpoint string, payload []byte) (allow, retry bool) {
	request, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(payload))
	if err != nil {
		return false, false
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+h.secret)
	response, err := h.client.Do(request)
	if err != nil {
		return false, true
	}
	defer response.Body.Close()
	if response.StatusCode >= 500 {
		return false, true
	}
	if response.StatusCode != http.StatusOK {
		return false, false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	var result struct{ Allow bool }
	if err != nil || len(body) > 4096 || json.Unmarshal(body, &result) != nil {
		return false, false
	}
	return result.Allow, false
}

// ListenAddress deliberately allows only an IP-literal loopback listener.
func ListenAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(strings.Trim(host, "[]")).IsLoopback() {
		return errors.New("admission must listen on a loopback IP")
	}
	return nil
}
