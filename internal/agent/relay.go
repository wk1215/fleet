package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"fleet/internal/proto"
)

const (
	relayPoolSize  = 8
	relayIdleTTL   = 60 * time.Second
	relayDialWait  = 10 * time.Second
	relayRetryWait = 2 * time.Second
)

// relayLoop keeps a pool of outbound TLS connections to fleet-relay. Each
// idle connection waits for the relay to hand it a target (the local agent
// port or sshd); after serving one stream it reconnects.
func (s *Server) relayLoop(ctx context.Context) {
	if s.cfg.Relay == nil {
		return
	}
	for ctx.Err() == nil {
		var wg sync.WaitGroup
		for i := 0; i < relayPoolSize; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.relayWorker(ctx)
			}()
		}
		wg.Wait()
		select {
		case <-ctx.Done():
			return
		case <-time.After(relayRetryWait):
		}
	}
}

func (s *Server) relayWorker(ctx context.Context) {
	for ctx.Err() == nil {
		conn, err := s.relayDial(ctx)
		if err != nil {
			s.logger.Printf("relay: connect: %v", err)
			sleepCtx(ctx, relayRetryWait)
			continue
		}
		if err := s.relayRegister(conn); err != nil {
			_ = conn.Close()
			s.logger.Printf("relay: register: %v", err)
			sleepCtx(ctx, relayRetryWait)
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(relayIdleTTL))
		frame, err := proto.ReadRelayFrame(conn)
		_ = conn.SetReadDeadline(time.Time{})
		if err != nil {
			_ = conn.Close()
			continue
		}
		if frame.Type != proto.RelayTarget {
			_ = conn.Close()
			continue
		}
		s.relayServe(ctx, conn, frame.Target)
		_ = conn.Close()
	}
}

func (s *Server) relayDial(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: relayDialWait, KeepAlive: 30 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", s.cfg.Relay.Addr)
	if err != nil {
		return nil, err
	}
	pin := normalizeRelayFP(s.cfg.Relay.Fingerprint)
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("relay presented no certificate")
			}
			got := normalizeRelayFP(Fingerprint(cs.PeerCertificates[0]))
			if pin == "" || got != pin {
				return fmt.Errorf("relay certificate fingerprint mismatch")
			}
			return nil
		},
	}
	tc := tls.Client(raw, tlsCfg)
	hctx, cancel := context.WithTimeout(ctx, relayDialWait)
	defer cancel()
	if err := tc.HandshakeContext(hctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tc, nil
}

func (s *Server) relayRegister(conn net.Conn) error {
	if err := proto.WriteRelayFrame(conn, proto.RelayFrame{
		Type:  proto.RelayRegister,
		Host:  s.cfg.Name,
		Token: s.cfg.Relay.Token,
	}); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(relayDialWait))
	resp, err := proto.ReadRelayFrame(conn)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return err
	}
	if resp.Type != proto.RelayOK {
		return fmt.Errorf("relay rejected registration: %s", resp.Error)
	}
	return nil
}

func (s *Server) relayServe(ctx context.Context, conn net.Conn, target string) {
	httpPort := portFromListen(s.cfg.Listen)
	sshPort := strconv.Itoa(s.cfg.SSHPort)
	if target != httpPort && target != sshPort {
		_ = proto.WriteRelayFrame(conn, proto.RelayFrame{Type: proto.RelayError, Error: "target not allowed"})
		return
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	local, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", target))
	if err != nil {
		_ = proto.WriteRelayFrame(conn, proto.RelayFrame{Type: proto.RelayError, Error: "local dial failed: " + err.Error()})
		return
	}
	if err := proto.WriteRelayFrame(conn, proto.RelayFrame{Type: proto.RelayOK}); err != nil {
		_ = local.Close()
		return
	}
	pipeConns(conn, local)
}

func pipeConns(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(a, b)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(b, a)
		done <- struct{}{}
	}()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func portFromListen(listen string) string {
	if _, port, err := net.SplitHostPort(listen); err == nil {
		return port
	}
	return "7443"
}

func normalizeRelayFP(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ReplaceAll(s, ":", "")
	return s
}
