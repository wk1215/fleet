package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"fleet/internal/proto"
)

func testServer(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "fleetd.json")
	cfg, err := Init(InitOptions{ConfigPath: cfgPath, Listen: "127.0.0.1:0", Root: root, Name: "test", SSHPort: 22})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	return srv, root
}

func TestResolveStaysInRoot(t *testing.T) {
	srv, root := testServer(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "f.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "leak")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outdir")); err != nil {
		t.Fatal(err)
	}

	ok := []string{"", "~", "~/sub/f.txt", "sub/f.txt", "sub/new-file.txt"}
	for _, p := range ok {
		if _, err := srv.resolve(p); err != nil {
			t.Errorf("resolve(%q) = %v, want ok", p, err)
		}
	}
	bad := []string{"../x", "sub/../../x", "/etc/passwd", "leak", "outdir/secret", "outdir/new", "~/../x"}
	for _, p := range bad {
		if _, err := srv.resolve(p); err == nil {
			t.Errorf("resolve(%q) succeeded, want forbidden", p)
		}
	}
}

func TestHandlerAuthAndTransfer(t *testing.T) {
	srv, root := testServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	do := func(method, path string, body io.Reader, token string, hdr map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set(proto.HeaderAuth, "Bearer "+token)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// No token -> 401.
	resp := do(http.MethodGet, proto.PathPing, nil, "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ping without token: status %d, want 401", resp.StatusCode)
	}
	// Bad token -> 401.
	resp = do(http.MethodGet, proto.PathPing, nil, "wrong", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ping with wrong token: status %d, want 401", resp.StatusCode)
	}
	// Good token -> 200 and JSON.
	resp = do(http.MethodGet, proto.PathPing, nil, srv.cfg.Token, nil)
	var ping proto.Ping
	if err := json.NewDecoder(resp.Body).Decode(&ping); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !ping.OK {
		t.Fatalf("ping: status %d, ping %+v", resp.StatusCode, ping)
	}

	// Upload to a directory via the filename header.
	payload := bytes.Repeat([]byte("abc"), 1000)
	resp = do(http.MethodPut, proto.PathPut+"?path=~/", bytes.NewReader(payload), srv.cfg.Token,
		map[string]string{proto.HeaderFileName: "up.bin"})
	var put proto.PutResult
	if err := json.NewDecoder(resp.Body).Decode(&put); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || put.Size != int64(len(payload)) {
		t.Fatalf("upload: status %d, result %+v", resp.StatusCode, put)
	}
	got, err := os.ReadFile(filepath.Join(root, "up.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: err=%v len=%d", err, len(got))
	}

	// Download it back.
	resp = do(http.MethodGet, proto.PathGet+"?path=~/up.bin", nil, srv.cfg.Token, nil)
	got, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
		t.Fatalf("download: status %d len=%d", resp.StatusCode, len(got))
	}

	// Escape attempt -> 403.
	resp = do(http.MethodGet, proto.PathGet+"?path=../../etc/passwd", nil, srv.cfg.Token, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("escape: status %d, want 403", resp.StatusCode)
	}

	// List.
	resp = do(http.MethodGet, proto.PathList+"?path=~", nil, srv.cfg.Token, nil)
	var list proto.ListResult
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(list.Entries) == 0 {
		t.Fatalf("list: status %d entries=%d", resp.StatusCode, len(list.Entries))
	}

	// Info.
	resp = do(http.MethodGet, proto.PathInfo, nil, srv.cfg.Token, nil)
	var info proto.Info
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || info.Hostname == "" || info.OS == "" {
		t.Fatalf("info: status %d info=%+v", resp.StatusCode, info)
	}
	if len(info.Capabilities) == 0 {
		t.Errorf("info should advertise capabilities: %+v", info)
	}
}

func TestInitIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fleetd.json")
	root := t.TempDir()
	a, err := Init(InitOptions{ConfigPath: path, Root: root, Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	fp1, err := FingerprintFile(a.CertFile)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Init(InitOptions{ConfigPath: path, Root: root, Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Token != b.Token {
		t.Error("token changed on re-init")
	}
	if b.Name != "b" {
		t.Errorf("name = %q, want b", b.Name)
	}
	fp2, _ := FingerprintFile(b.CertFile)
	if fp1 != fp2 {
		t.Error("certificate changed on re-init")
	}
	if len(fp1) != len("sha256:")+64 {
		t.Errorf("unexpected fingerprint %q", fp1)
	}
	// Reset token.
	c, err := Init(InitOptions{ConfigPath: path, Root: root, ResetToken: true})
	if err != nil {
		t.Fatal(err)
	}
	if c.Token == a.Token {
		t.Error("token was not rotated")
	}
}

func TestWithin(t *testing.T) {
	root := string(filepath.Separator) + filepath.Join("srv", "root")
	if !within(root, filepath.Join(root, "a", "b")) {
		t.Error("child should be within")
	}
	if within(root, filepath.Join(root, "..", "other")) {
		t.Error("sibling must not be within")
	}
}
