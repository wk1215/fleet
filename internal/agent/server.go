package agent

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fleet/internal/proto"
	"fleet/internal/version"
)

var errForbidden = errors.New("path is outside the agent root")

// Server is the fleet agent.
type Server struct {
	cfg       *Config
	root      string
	tlsConfig *tls.Config
	started   time.Time
	logger    *log.Logger
	token     []byte
	allowed   []*net.IPNet

	cacheMu   sync.Mutex
	cacheInfo proto.Info
	cacheAt   time.Time

	gpuMu sync.RWMutex
	gpus  []proto.GPU
}

// NewServer validates the config and prepares TLS.
func NewServer(cfg *Config, logger *log.Logger) (*Server, error) {
	if logger == nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
	}
	if cfg.Token == "" {
		return nil, errors.New("agent has no token; run `fleetd init` first")
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS key pair: %w", err)
	}
	root, err := filepath.Abs(cfg.Root)
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	s := &Server{
		cfg:     cfg,
		root:    root,
		started: time.Now(),
		logger:  logger,
		token:   []byte(cfg.Token),
	}
	s.tlsConfig = &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"http/1.1"}, // avoid HTTP/2 flow-control overhead for bulk transfers
	}
	for _, a := range cfg.AllowedIPs {
		ipnet, err := parseAllowed(a)
		if err != nil {
			return nil, fmt.Errorf("allowed_ips: %w", err)
		}
		s.allowed = append(s.allowed, ipnet)
	}
	// Collect GPUs once at startup so the very first /v1/info already has them.
	s.gpus = collectGPUs()
	return s, nil
}

// refreshGPUs re-reads the GPU inventory (cached; refreshed every minute).
func (s *Server) refreshGPUs() {
	g := collectGPUs()
	s.gpuMu.Lock()
	s.gpus = g
	s.gpuMu.Unlock()
}

func (s *Server) gpuSnapshot() []proto.GPU {
	s.gpuMu.RLock()
	defer s.gpuMu.RUnlock()
	if len(s.gpus) == 0 {
		return nil
	}
	out := make([]proto.GPU, len(s.gpus))
	copy(out, s.gpus)
	return out
}

func (s *Server) gpuLoop(ctx context.Context) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.refreshGPUs()
		}
	}
}

func parseAllowed(s string) (*net.IPNet, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, err
		}
		return n, nil
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return nil, fmt.Errorf("invalid IP %q", s)
	}
	bits := 32
	if ip.To4() == nil {
		bits = 128
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}, nil
}

// Listen opens the TCP listener wrapped in TLS.
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(ln, s.tlsConfig), nil
}

// Serve runs the HTTP server until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          s.logger,
	}
	go s.gpuLoop(ctx)
	go s.relayLoop(ctx)
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Handler returns the authenticated HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(proto.PathPing, s.handlePing)
	mux.HandleFunc(proto.PathInfo, s.handleInfo)
	mux.HandleFunc(proto.PathList, s.handleList)
	mux.HandleFunc(proto.PathGet, s.handleGet)
	mux.HandleFunc(proto.PathPut, s.handlePut)
	return s.middleware(mux)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(proto.HeaderAgent, version.Version)
		if !s.ipAllowed(r) {
			httpError(w, http.StatusForbidden, "source IP not allowed")
			return
		}
		got := r.Header.Get(proto.HeaderAuth)
		got = strings.TrimPrefix(got, "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), s.token) != 1 {
			httpError(w, http.StatusUnauthorized, "invalid token")
			return
		}
		if s.cfg.Verbose {
			start := time.Now()
			next.ServeHTTP(w, r)
			s.logger.Printf("%s %s %s %s", r.RemoteAddr, r.Method, r.URL.Path, time.Since(start).Round(time.Microsecond))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ipAllowed(r *http.Request) bool {
	if len(s.allowed) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range s.allowed {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	host, _ := os.Hostname()
	writeJSON(w, http.StatusOK, proto.Ping{
		OK:         true,
		APIVersion: proto.APIVersion,
		Version:    version.Version,
		Hostname:   host,
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	s.cacheMu.Lock()
	if time.Since(s.cacheAt) > 700*time.Millisecond {
		s.cacheInfo = s.collectInfo()
		s.cacheAt = time.Now()
	}
	info := s.cacheInfo
	s.cacheMu.Unlock()
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	abs, err := s.resolve(r.URL.Query().Get("path"))
	if err != nil {
		s.writePathError(w, err)
		return
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		httpError(w, statusFor(err), err.Error())
		return
	}
	out := proto.ListResult{Path: abs, Entries: make([]proto.FileEntry, 0, len(entries))}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out.Entries = append(out.Entries, proto.FileEntry{
			Name:    e.Name(),
			Size:    fi.Size(),
			Mode:    fi.Mode().String(),
			ModTime: fi.ModTime(),
			IsDir:   e.IsDir(),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	abs, err := s.resolve(r.URL.Query().Get("path"))
	if err != nil {
		s.writePathError(w, err)
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		httpError(w, statusFor(err), err.Error())
		return
	}
	if fi.IsDir() {
		httpError(w, http.StatusBadRequest, "path is a directory; use /v1/list")
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		httpError(w, statusFor(err), err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Fleet-Name", fi.Name())
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (s *Server) handlePut(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("path")
	abs, err := s.resolve(raw)
	if err != nil {
		s.writePathError(w, err)
		return
	}
	// Uploading to a directory: derive the file name from the header.
	fi, statErr := os.Stat(abs)
	toDir := (statErr == nil && fi.IsDir()) || strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, `\`)
	if toDir {
		name := filepath.Base(r.Header.Get(proto.HeaderFileName))
		if name == "" || name == "." || name == string(filepath.Separator) {
			httpError(w, http.StatusBadRequest, "upload target is a directory but no filename was given")
			return
		}
		abs, err = s.resolve(filepath.Join(abs, name))
		if err != nil {
			s.writePathError(w, err)
			return
		}
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		httpError(w, http.StatusBadRequest, "upload target is a directory")
		return
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		httpError(w, statusFor(err), err.Error())
		return
	}

	body := io.Reader(r.Body)
	if s.cfg.MaxUploadBytes > 0 {
		body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes)
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".fleet-upload-*")
	if err != nil {
		httpError(w, statusFor(err), err.Error())
		return
	}
	tmpName := tmp.Name()
	_ = tmp.Chmod(0o644) // CreateTemp uses 0600; uploaded files should be world-readable like a normal save
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	buf := make([]byte, 256<<10)
	n, err := io.CopyBuffer(tmp, body, buf)
	if err != nil {
		cleanup()
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		httpError(w, statusFor(err), err.Error())
		return
	}
	if err := os.Rename(tmpName, abs); err != nil {
		os.Remove(tmpName)
		httpError(w, statusFor(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, proto.PutResult{Path: abs, Size: n})
}

func (s *Server) writePathError(w http.ResponseWriter, err error) {
	if errors.Is(err, errForbidden) {
		httpError(w, http.StatusForbidden, err.Error())
		return
	}
	httpError(w, statusFor(err), err.Error())
}

// resolve maps a client path into the agent root and rejects escapes via
// "..", absolute paths outside the root and symlinks pointing outside.
func (s *Server) resolve(p string) (string, error) {
	root := s.root
	if p == "" || p == "~" {
		return root, nil
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = p[2:]
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p = filepath.Clean(p)
	if !within(root, p) {
		return "", errForbidden
	}
	real, err := evalDeepest(p)
	if err != nil {
		return "", err
	}
	if !within(root, real) {
		return "", errForbidden
	}
	return real, nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// evalDeepest resolves symlinks in the deepest existing ancestor of p, so that
// non-existent upload targets are still checked for escapes.
func evalDeepest(p string) (string, error) {
	cur := p
	var tail []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("path does not exist")
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, proto.Error{Error: msg})
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound
	case errors.Is(err, os.ErrPermission):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}
