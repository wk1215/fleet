package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fleet/internal/agent"
	"fleet/internal/proto"
)

// Client talks to one agent. It keeps idle connections alive so repeated
// probes cost a single round trip.
type Client struct {
	Host Host

	mu       sync.Mutex
	pin      string
	observed string
	tr       *http.Transport
	timeout  time.Duration
}

// NewClient builds a client for a host.
func NewClient(h Host) *Client {
	timeout := time.Duration(h.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	c := &Client{Host: h, timeout: timeout, pin: normalizePin(h.Fingerprint)}
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // replaced by certificate pinning below
		ClientSessionCache: tls.NewLRUClientSessionCache(4),
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("agent presented no certificate")
			}
			got := agent.Fingerprint(cs.PeerCertificates[0])
			c.mu.Lock()
			c.observed = got
			pin := c.pin
			c.mu.Unlock()
			if pin != "" && normalizePin(got) != pin {
				return fmt.Errorf("certificate fingerprint mismatch (expected %s, got %s)", pin, got)
			}
			return nil
		},
	}
	tr := &http.Transport{
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     false,
		DisableCompression:    true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: 5 * time.Second,
	}
	if h.Relay != nil {
		relay := *h.Relay
		hostName := h.Name
		_, port := splitHostPort(h.Addr, "7443")
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialRelayTunnel(ctx, relay, hostName, port, timeout)
		}
	} else {
		tr.DialContext = (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext
	}
	c.tr = tr
	return c
}

// CloseIdleConnections releases pooled sockets.
func (c *Client) CloseIdleConnections() { c.tr.CloseIdleConnections() }

// Pin returns the observed server certificate fingerprint.
func (c *Client) Pin() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.observed != "" {
		return c.observed
	}
	return c.Host.Fingerprint
}

// SetPin pins the client to a certificate fingerprint (used after TOFU).
func (c *Client) SetPin(fp string) {
	c.mu.Lock()
	c.pin = normalizePin(fp)
	c.mu.Unlock()
}

func normalizePin(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ReplaceAll(s, ":", "")
	return s
}

func (c *Client) url(path string) string {
	return "https://" + c.Host.Addr + path
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, hdr http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set(proto.HeaderAuth, "Bearer "+c.Host.Token)
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := c.tr.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		var e proto.Error
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return nil, fmt.Errorf("%s: %s", http.StatusText(resp.StatusCode), e.Error)
		}
		return nil, fmt.Errorf("%s", http.StatusText(resp.StatusCode))
	}
	return resp, nil
}

// Ping checks liveness with the smallest possible response.
func (c *Client) Ping(ctx context.Context) (*proto.Ping, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.do(ctx, http.MethodGet, proto.PathPing, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var p proto.Ping
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return nil, err
	}
	if !p.OK {
		return nil, errors.New("agent reported not ok")
	}
	return &p, nil
}

// Info fetches the full host snapshot.
func (c *Client) Info(ctx context.Context) (*proto.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.do(ctx, http.MethodGet, proto.PathInfo, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var info proto.Info
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

// List lists a remote directory.
func (c *Client) List(ctx context.Context, path string) (*proto.ListResult, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	q := url.Values{"path": {path}}
	resp, err := c.do(ctx, http.MethodGet, proto.PathList+"?"+q.Encode(), nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out proto.ListResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Probe is the result of one liveness check.
type Probe struct {
	Online  bool
	Latency time.Duration
	Info    *proto.Info
	Err     string
	Pin     string
	At      time.Time
	// Denied is true when the agent rejected us (bad token or pinned
	// certificate mismatch) rather than being unreachable.
	Denied bool
}

// Probe performs a single info request and times it end to end.
func (c *Client) Probe(ctx context.Context) Probe {
	start := time.Now()
	info, err := c.Info(ctx)
	p := Probe{At: time.Now(), Latency: time.Since(start), Pin: c.Pin()}
	if err != nil {
		p.Err = err.Error()
		if strings.Contains(p.Err, "Unauthorized") || strings.Contains(p.Err, "fingerprint mismatch") {
			p.Denied = true
		}
		return p
	}
	p.Online = true
	p.Info = info
	return p
}

// ProbeAll probes hosts concurrently, preserving input order.
func ProbeAll(ctx context.Context, hosts []Host, workers int) []Probe {
	if workers <= 0 {
		workers = 16
	}
	out := make([]Probe, len(hosts))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := range hosts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c := NewClient(hosts[i])
			defer c.CloseIdleConnections()
			out[i] = c.Probe(ctx)
		}(i)
	}
	wg.Wait()
	return out
}

// Progress reports transfer progress; it is called at most every ~120ms.
type Progress func(done, total int64)

type progressReader struct {
	r     io.Reader
	done  int64
	total int64
	last  time.Time
	fn    Progress
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if n > 0 && p.fn != nil && (time.Since(p.last) >= 120*time.Millisecond || p.done >= p.total) {
		p.last = time.Now()
		p.fn(p.done, p.total)
	}
	return n, err
}

// Upload sends a local file to the agent. remotePath may be a directory
// (trailing slash or existing directory) or a full target path.
func (c *Client) Upload(ctx context.Context, localPath, remotePath string, progress Progress) (proto.PutResult, error) {
	var out proto.PutResult
	f, err := os.Open(localPath)
	if err != nil {
		return out, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return out, err
	}
	if fi.IsDir() {
		return out, errors.New("uploading directories is not supported yet; upload an archive")
	}
	if remotePath == "" {
		remotePath = "~/"
	}
	q := url.Values{"path": {remotePath}}
	hdr := http.Header{
		proto.HeaderFileName: {fi.Name()},
		"Content-Type":       {"application/octet-stream"},
	}
	body := io.Reader(f)
	if progress != nil {
		body = &progressReader{r: f, total: fi.Size(), fn: progress}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url(proto.PathPut+"?"+q.Encode()), body)
	if err != nil {
		return out, err
	}
	req.ContentLength = fi.Size()
	req.Header.Set(proto.HeaderAuth, "Bearer "+c.Host.Token)
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := c.tr.RoundTrip(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var e proto.Error
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return out, fmt.Errorf("upload failed: %s", e.Error)
		}
		return out, fmt.Errorf("upload failed: %s", http.StatusText(resp.StatusCode))
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

// Download fetches a remote file. When localPath is empty or a directory, the
// remote base name is used. The returned path is the final local file.
func (c *Client) Download(ctx context.Context, remotePath, localPath string, progress Progress) (string, int64, error) {
	if remotePath == "" {
		return "", 0, errors.New("remote path is required")
	}
	q := url.Values{"path": {remotePath}}
	resp, err := c.do(ctx, http.MethodGet, proto.PathGet+"?"+q.Encode(), nil, nil)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	name := filepath.Base(resp.Header.Get("X-Fleet-Name"))
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = filepath.Base(strings.TrimRight(remotePath, "/\\"))
	}
	if name == "" || name == "." {
		return "", 0, errors.New("cannot determine remote file name")
	}
	dest := localPath
	if dest == "" || strings.HasSuffix(dest, "/") || strings.HasSuffix(dest, `\`) {
		dir := dest
		if dir == "" {
			dir = defaultDownloadDir()
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", 0, err
		}
		dest = filepath.Join(dir, name)
	} else if fi, err := os.Stat(dest); err == nil && fi.IsDir() {
		dest = filepath.Join(dest, name)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".fleet-download-*")
	if err != nil {
		return "", 0, err
	}
	tmpName := tmp.Name()
	var written int64
	copyErr := func() error {
		var src io.Reader = resp.Body
		if progress != nil {
			src = &progressReader{r: resp.Body, total: resp.ContentLength, fn: progress}
		}
		buf := make([]byte, 256<<10)
		n, err := io.CopyBuffer(tmp, src, buf)
		written = n
		if err != nil {
			return err
		}
		return tmp.Close()
	}()
	if copyErr != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", 0, copyErr
	}
	if err := os.Rename(tmpName, dest); err != nil {
		os.Remove(tmpName)
		return "", 0, err
	}
	return dest, written, nil
}

func defaultDownloadDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		d := filepath.Join(home, "Downloads")
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
		return home
	}
	return "."
}
