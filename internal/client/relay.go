package client

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	"fleet/internal/agent"
	"fleet/internal/proto"
)

// dialRelayTunnel opens a TLS connection to fleet-relay and asks it to bridge
// to host:target. The returned connection is the raw tunnel; the caller then
// performs the end-to-end TLS handshake with the agent (or SSH for target 22).
// DialRelayTunnel is the exported form used by the `relay-dial` subcommand.
func DialRelayTunnel(ctx context.Context, relay proto.RelayConfig, host, target string, timeout time.Duration) (net.Conn, error) {
	return dialRelayTunnel(ctx, relay, host, target, timeout)
}

func dialRelayTunnel(ctx context.Context, relay proto.RelayConfig, host, target string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if relay.Addr == "" || relay.Token == "" {
		return nil, errors.New("relay addr/token missing")
	}
	pin := normalizePin(relay.Fingerprint)
	if pin == "" {
		return nil, errors.New("relay fingerprint missing")
	}
	d := net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", NormalizeAddr(relay.Addr))
	if err != nil {
		return nil, fmt.Errorf("relay dial: %w", err)
	}
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("relay presented no certificate")
			}
			if normalizePin(agent.Fingerprint(cs.PeerCertificates[0])) != pin {
				return errors.New("relay certificate fingerprint mismatch")
			}
			return nil
		},
	}
	tc := tls.Client(raw, tlsCfg)
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := tc.HandshakeContext(hctx); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("relay TLS: %w", err)
	}
	if err := proto.WriteRelayFrame(tc, proto.RelayFrame{
		Type:   proto.RelayConnect,
		Host:   host,
		Token:  relay.Token,
		Target: target,
	}); err != nil {
		_ = tc.Close()
		return nil, err
	}
	_ = tc.SetReadDeadline(time.Now().Add(timeout))
	resp, err := proto.ReadRelayFrame(tc)
	_ = tc.SetReadDeadline(time.Time{})
	if err != nil {
		_ = tc.Close()
		return nil, fmt.Errorf("relay handshake: %w", err)
	}
	if resp.Type != proto.RelayOK {
		_ = tc.Close()
		if resp.Error == "" {
			resp.Error = "relay rejected connection"
		}
		return nil, errors.New(resp.Error)
	}
	return tc, nil
}
