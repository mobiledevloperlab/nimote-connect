package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/privatefile"
	"github.com/mobiledevloperlab/nimote-connect/internal/thirdparty/tailcat"
	"tailscale.com/derp"
	"tailscale.com/derp/derphttp"
	"tailscale.com/derp/derpserver"
	"tailscale.com/disco"
	"tailscale.com/net/netmon"
	"tailscale.com/types/key"
)

// Run the real command entrypoint in a child with a process-local test CA.
func TestWorkerCommandChild(t *testing.T) {
	if os.Getenv("NIMOTE_TEST_WORKER_CHILD") != "1" {
		t.Skip("child process entrypoint")
	}
	data, err := os.ReadFile(os.Getenv("NIMOTE_TEST_WORKER_CERT"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(data)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	x509.SetFallbackRoots(roots)
	os.Args = append([]string{os.Args[0]}, flag.Args()...)
	flag.CommandLine = flag.NewFlagSet("nimote-udp-relay", flag.ExitOnError)
	main()
}

func TestWorkerCommandAllocatesThroughHTTPS(t *testing.T) {
	svc := derpserver.New(key.NewNode(), t.Logf)
	relay := httptest.NewTLSServer(derpserver.Handler(svc))
	defer func() { svc.Close(); relay.Close() }()
	peer, worker := key.NewNode(), key.NewNode()
	host, from := key.NewDisco(), key.NewDisco()
	secret := strings.Repeat("x", 32)
	admission := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+secret || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body["relayNode"] != worker.Public().String() || body["clientNode"] != peer.Public().String() || body["hostDisco"] != host.Public().String() {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		json.NewEncoder(w).Encode(map[string]int{"leaseMs": 30000})
	}))
	defer admission.Close()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "ca.der"), filepath.Join(dir, "worker.key")
	if err := os.WriteFile(certPath, relay.Certificate().Raw, 0600); err != nil {
		t.Fatal(err)
	}
	encoded, err := worker.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyPath, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if err = privatefile.Secure(keyPath, 0o600); err != nil {
		t.Fatal(err)
	}
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := socket.LocalAddr().(*net.UDPAddr).AddrPort()
	socket.Close()
	ctx, stop := context.WithTimeout(context.Background(), 12*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWorkerCommandChild$", "--", "-key", keyPath,
		"-derp", relay.URL+"/derp", "-admission", admission.URL, "-endpoints", endpoint.String())
	cmd.Env = append(os.Environ(), "GODEBUG=x509usefallbackroots=1", "NIMOTE_TEST_WORKER_CHILD=1", "NIMOTE_TEST_WORKER_CERT="+certPath, "NIMOTE_PEER_RELAY_ADMISSION_SECRET="+secret)
	var output bytes.Buffer
	cmd.Stderr = &output
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if runtime.GOOS == "windows" {
			// Windows has no os.Process.Signal(os.Interrupt).
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if t.Failed() {
				t.Logf("worker stderr: %s", output.String())
			}
			return
		}
		_ = cmd.Process.Signal(os.Interrupt)
		if err := cmd.Wait(); err != nil {
			t.Errorf("worker exit: %v %s", err, output.String())
		}
	}()
	client, err := derphttp.NewClient(peer, relay.URL+"/derp", t.Logf, netmon.NewStatic())
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(relay.Certificate())
	client.TLSConfig = &tls.Config{RootCAs: roots}
	defer client.Close()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	received := make(chan []byte, 1)
	go func() {
		for {
			msg, err := client.Recv()
			if err != nil {
				return
			}
			if p, ok := msg.(derp.ReceivedPacket); ok && p.Source == worker.Public() {
				received <- bytes.Clone(p.Data)
				return
			}
		}
	}()
	shared := from.Shared(tailcat.DiscoPublicForNode(worker).DiscoPublic)
	request := disco.AllocateUDPRelayEndpointRequest{Generation: 1, ClientDisco: key.NewSortedPairOfDiscoPublic(from.Public(), host.Public()).Get()}
	packet := append([]byte(disco.Magic), from.Public().AppendTo(nil)...)
	packet = append(packet, shared.Seal(request.AppendMarshal(nil))...)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("no authenticated allocation received")
		case <-tick.C:
			if err := client.Send(worker.Public(), packet); err != nil {
				t.Fatal(err)
			}
		case data := <-received:
			if len(data) < len(disco.Magic)+32 {
				t.Fatal("short disco response")
			}
			clear, ok := shared.Open(data[len(disco.Magic)+32:])
			if !ok {
				t.Fatal("allocation response authentication failed")
			}
			msg, err := disco.Parse(clear)
			response, ok := msg.(*disco.AllocateUDPRelayEndpointResponse)
			if err != nil || !ok || response.Generation != 1 || response.VNI == 0 || response.ClientDisco != request.ClientDisco ||
				len(response.AddrPorts) != 1 || response.AddrPorts[0] != endpoint {
				t.Fatal("invalid worker allocation")
			}
			return
		}
	}
}
