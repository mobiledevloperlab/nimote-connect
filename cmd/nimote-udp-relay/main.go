// Command nimote-udp-relay runs an independent, pair-authorized Tailscale UDP relay.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/derp/derphttp"
	"tailscale.com/net/netmon"
	"tailscale.com/types/key"
)

func main() {
	keyFile := flag.String("key", "", "private node key file (owner only)")
	show := flag.Bool("print-public", false, "print public discovery identity from the existing key")
	create := flag.Bool("init-key", false, "create a new private key file and print the public identity")
	derpURL := flag.String("derp", "", "HTTPS DERP URL in the advertised home region")
	admission := flag.String("admission", "", "HTTPS pair admission function")
	endpoints := flag.String("endpoints", "", "comma-separated advertised UDP IP:port addresses")
	flag.Parse()
	if *create {
		k := key.NewNode()
		encoded, err := k.MarshalText()
		if err != nil {
			log.Fatal(err)
		}
		f, err := os.OpenFile(*keyFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			log.Fatal(err)
		}
		if err = privatefile.Secure(*keyFile, 0o600); err != nil {
			_ = f.Close()
			_ = os.Remove(*keyFile)
			log.Fatal(err)
		}
		if _, err = f.Write(encoded); err != nil {
			log.Fatal(err)
		}
		if err = f.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Node=%s\nDisco=%s\n", k.Public(), tailcat.DiscoPublicForNode(k).String())
		return
	}
	info, err := os.Stat(*keyFile)
	if err != nil || !privatefile.IsPrivate(*keyFile, info) || info.Size() > 512 {
		log.Fatal("private key requires an owner-only regular file")
	}
	data, err := os.ReadFile(*keyFile)
	if err != nil {
		log.Fatal(err)
	}
	var k key.NodePrivate
	if err = k.UnmarshalText(bytes.TrimSpace(data)); err != nil || k.IsZero() {
		log.Fatal("invalid private node identity")
	}
	if *show {
		fmt.Printf("Node=%s\nDisco=%s\n", k.Public(), tailcat.DiscoPublicForNode(k).String())
		return
	}
	for _, raw := range []string{*derpURL, *admission} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			log.Fatal("DERP and admission URLs require HTTPS")
		}
	}
	var addrs []netip.AddrPort
	for _, raw := range strings.Split(*endpoints, ",") {
		a, err := netip.ParseAddrPort(strings.TrimSpace(raw))
		if err != nil {
			log.Fatal("invalid UDP endpoint")
		}
		addrs = append(addrs, a)
	}
	secret := os.Getenv("NIMOTE_PEER_RELAY_ADMISSION_SECRET")
	if len(secret) < 32 {
		log.Fatal("missing pair admission credential")
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	authorize := func(ctx context.Context, node key.NodePublic, host key.DiscoPublic) (time.Duration, error) {
		body, _ := json.Marshal(map[string]string{"clientNode": node.String(), "hostDisco": host.String(), "relayNode": k.Public().String()})
		req, err := http.NewRequestWithContext(ctx, "POST", *admission, bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		res, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
			return 0, nil
		}
		if res.StatusCode != 200 {
			return 0, errors.New("admission unavailable")
		}
		var v struct{ LeaseMs int64 }
		if err = json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&v); err != nil || v.LeaseMs < 0 || v.LeaseMs > 90000 {
			return 0, errors.New("invalid lease response")
		}
		return time.Duration(v.LeaseMs) * time.Millisecond, nil
	}
	conn, err := derphttp.NewClient(k, *derpURL, log.Printf, netmon.NewStatic())
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	worker, err := tailcat.NewRelayWorker(addrs, log.Printf)
	if err != nil {
		log.Fatal(err)
	}
	if err = worker.Serve(ctx, conn, k, authorize); err != nil {
		log.Fatal(err)
	}
}
