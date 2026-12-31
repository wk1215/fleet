package relay

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"fleet/internal/proto"
)

type idleConn struct {
	conn  net.Conn
	added time.Time
}

// Server is the fleet-relay server.
type Server struct {
	cfg       *Config
	tlsConfig *tls.Config
	logger    *log.Logger

	mu   sync.Mutex
	idle map[string][]idleConn
}

// NewServer loads the relay certificate.
func NewServer(cfg *Config, logger *log.Logger) (*Server, error) {
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
	if cfg.Token == "" {
		return nil, errors.New("relay has no token; run `fleet-relay init` first")
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg: cfg,
		tlsConfig: &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS13,
		},
		logger: logger,
		idle:   make(map[string][]idleConn),
	}, nil
}

// Listen opens the TLS listener.
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(ln, s.tlsConfig), nil
}

// Serve accepts relay connections until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(c)
	}
}

func (s *Server) auth(token string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.Token)) == 1
}

func (s *Server) writeErr(c net.Conn, msg string) {
	_ = proto.WriteRelayFrame(c, proto.RelayFrame{Type: proto.RelayError, Error: msg})
}

func (s *Server) handle(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	frame, err := proto.ReadRelayFrame(c)
	if err != nil {
		_ = c.Close()
		return
	}
	_ = c.SetReadDeadline(time.Time{})

	switch frame.Type {
	case proto.RelayRegister:
		if !s.auth(frame.Token) || frame.Host == "" {
			s.writeErr(c, "unauthorized")
			_ = c.Close()
			return
		}
		if err := proto.WriteRelayFrame(c, proto.RelayFrame{Type: proto.RelayOK}); err != nil {
			_ = c.Close()
			return
		}
		s.addIdle(frame.Host, c)
	case proto.RelayConnect:
		if !s.auth(frame.Token) || frame.Host == "" || frame.Target == "" {
			s.writeErr(c, "unauthorized or missing host/target")
			_ = c.Close()
			return
		}
		s.dispatch(c, frame.Host, frame.Target)
	default:
		s.writeErr(c, "unknown frame")
		_ = c.Close()
	}
}

func (s *Server) addIdle(host string, c net.Conn) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.idle[host]
	// Drop stale idle connections (agents rotate them every 60s).
	kept := list[:0]
	for _, ic := range list {
		if now.Sub(ic.added) > 2*time.Minute || len(kept) >= 64 {
			_ = ic.conn.Close()
			continue
		}
		kept = append(kept, ic)
	}
	s.idle[host] = append(kept, idleConn{conn: c, added: now})
}

func (s *Server) popIdle(host string) (net.Conn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.idle[host]
	if len(list) == 0 {
		return nil, false
	}
	// Prefer the newest connection: older idle entries may already have been
	// rotated/closed by the agent.
	ic := list[len(list)-1]
	s.idle[host] = list[:len(list)-1]
	return ic.conn, true
}

func (s *Server) dispatch(client net.Conn, host, target string) {
	deadline := time.Now().Add(6 * time.Second)
	for {
		agentConn, ok := s.popIdle(host)
		if !ok {
			s.writeErr(client, "host is not connected to the relay")
			_ = client.Close()
			return
		}
		_ = agentConn.SetDeadline(time.Now().Add(2 * time.Second))
		if err := proto.WriteRelayFrame(agentConn, proto.RelayFrame{Type: proto.RelayTarget, Target: target}); err != nil {
			_ = agentConn.Close()
			if time.Now().After(deadline) {
				s.writeErr(client, "no live agent connection")
				_ = client.Close()
				return
			}
			continue
		}
		resp, err := proto.ReadRelayFrame(agentConn)
		if err != nil || resp.Type != proto.RelayOK {
			_ = agentConn.Close()
			if time.Now().After(deadline) {
				msg := "agent did not accept the connection"
				if resp.Error != "" {
					msg = resp.Error
				}
				s.writeErr(client, msg)
				_ = client.Close()
				return
			}
			continue
		}
		_ = agentConn.SetDeadline(time.Time{})
		if err := proto.WriteRelayFrame(client, proto.RelayFrame{Type: proto.RelayOK}); err != nil {
			_ = agentConn.Close()
			_ = client.Close()
			return
		}
		pipe(client, agentConn)
		return
	}
}

func pipe(a, b net.Conn) {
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
