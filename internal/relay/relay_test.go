package relay_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"fleet/internal/agent"
	"fleet/internal/client"
	"fleet/internal/proto"
	"fleet/internal/relay"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func TestAgentClientThroughRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	discard := log.New(io.Discard, "", 0)

	// Relay server on a random port.
	relayPath := filepath.Join(t.TempDir(), "relay.json")
	rcfg, err := relay.Init(relay.InitOptions{ConfigPath: relayPath, Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	rsrv, err := relay.NewServer(rcfg, discard)
	if err != nil {
		t.Fatal(err)
	}
	rln, err := rsrv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	relayAddr := rln.Addr().String()
	relayFP, err := relay.FingerprintFile(rcfg.CertFile)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = rsrv.Serve(ctx, rln) }()

	// Fake sshd target on a random port (agent allows target == SSHPort).
	sshPort := freePort(t)
	sshLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", sshPort))
	if err != nil {
		t.Fatal(err)
	}
	defer sshLn.Close()
	go func() {
		for {
			c, err := sshLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()

	// Agent on a random port, configured to register with the relay.
	agentPort := freePort(t)
	root := t.TempDir()
	agentPath := filepath.Join(t.TempDir(), "fleetd.json")
	acfg, err := agent.Init(agent.InitOptions{
		ConfigPath:       agentPath,
		Listen:           fmt.Sprintf("127.0.0.1:%d", agentPort),
		Root:             root,
		Name:             "relay-host",
		SSHPort:          sshPort,
		RelayAddr:        relayAddr,
		RelayToken:       rcfg.Token,
		RelayFingerprint: relayFP,
	})
	if err != nil {
		t.Fatal(err)
	}
	agentFP, err := agent.FingerprintFile(acfg.CertFile)
	if err != nil {
		t.Fatal(err)
	}
	asrv, err := agent.NewServer(acfg, discard)
	if err != nil {
		t.Fatal(err)
	}
	aln, err := asrv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = asrv.Serve(ctx, aln) }()

	host := client.Host{
		Name:        "relay-host",
		Addr:        fmt.Sprintf("127.0.0.1:%d", agentPort),
		Token:       acfg.Token,
		Fingerprint: agentFP,
		SSHPort:     sshPort,
		TimeoutMS:   3000,
		Relay: &proto.RelayConfig{
			Addr:        relayAddr,
			Token:       rcfg.Token,
			Fingerprint: relayFP,
		},
	}
	c := client.NewClient(host)
	defer c.CloseIdleConnections()

	// Wait for the agent's relay pool to register.
	var probe client.Probe
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		probe = c.Probe(context.Background())
		if probe.Online {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !probe.Online {
		t.Fatalf("probe through relay failed: %s", probe.Err)
	}
	if probe.Info == nil || probe.Info.Hostname == "" {
		t.Fatalf("missing info through relay: %+v", probe.Info)
	}

	// File transfer through the relay.
	payload := bytes.Repeat([]byte("relay-data-"), 5000)
	local := filepath.Join(t.TempDir(), "up.bin")
	if err := os.WriteFile(local, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := c.Upload(context.Background(), local, "~/up.bin", nil)
	if err != nil {
		t.Fatalf("upload through relay: %v", err)
	}
	if res.Size != int64(len(payload)) {
		t.Fatalf("upload size = %d, want %d", res.Size, len(payload))
	}
	got, err := os.ReadFile(filepath.Join(root, "up.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: %v len=%d", err, len(got))
	}
	dest, n, err := c.Download(context.Background(), "~/up.bin", filepath.Join(t.TempDir(), "down.bin"), nil)
	if err != nil {
		t.Fatalf("download through relay: %v", err)
	}
	got, err = os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) || n != int64(len(payload)) {
		t.Fatalf("downloaded content mismatch: %v len=%d", err, len(got))
	}

	// The SSH target is reachable through the relay as well (ProxyCommand path).
	sshConn, err := client.DialRelayTunnel(context.Background(), *host.Relay, host.Name, strconv.Itoa(sshPort), 3*time.Second)
	if err != nil {
		t.Fatalf("relay tunnel to ssh target: %v", err)
	}
	_, _ = sshConn.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(sshConn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("ssh tunnel echo: %q err=%v", string(buf), err)
	}
	_ = sshConn.Close()

	// Wrong relay token must be rejected.
	bad := host
	badRelay := *host.Relay
	badRelay.Token = "wrong"
	bad.Relay = &badRelay
	bc := client.NewClient(bad)
	defer bc.CloseIdleConnections()
	if p := bc.Probe(context.Background()); p.Online {
		t.Fatalf("bad relay token unexpectedly succeeded")
	}
}
