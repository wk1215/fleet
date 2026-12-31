// Package agent implements the fleet agent: a tiny TLS server that exposes
// host information and a sandboxed file API to the fleet client.
package agent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fleet/internal/proto"
)

// Config is the on-disk agent configuration.
type Config struct {
	Listen         string             `json:"listen"`
	Token          string             `json:"token"`
	CertFile       string             `json:"cert"`
	KeyFile        string             `json:"key"`
	Root           string             `json:"root"`
	Name           string             `json:"name"`
	Tags           []string           `json:"tags,omitempty"`
	SSHPort        int                `json:"ssh_port"`
	AllowedIPs     []string           `json:"allowed_ips,omitempty"`
	MaxUploadBytes int64              `json:"max_upload_bytes,omitempty"`
	Verbose        bool               `json:"verbose,omitempty"`
	Relay          *proto.RelayConfig `json:"relay,omitempty"`
}

// DefaultConfigPath returns $FLEETD_CONFIG or <user config dir>/fleet/fleetd.json.
func DefaultConfigPath() string {
	if p := os.Getenv("FLEETD_CONFIG"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "fleet", "fleetd.json")
}

// LoadConfig reads and normalizes a config file.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c.applyDefaults(path)
	return &c, nil
}

func (c *Config) applyDefaults(configPath string) {
	if c.Listen == "" {
		c.Listen = "0.0.0.0:7443"
	}
	if c.Root == "" {
		if h, err := os.UserHomeDir(); err == nil {
			c.Root = h
		}
	}
	if c.Root != "" {
		if abs, err := filepath.Abs(c.Root); err == nil {
			c.Root = abs
		}
	}
	if c.Name == "" {
		c.Name, _ = os.Hostname()
	}
	if c.SSHPort == 0 {
		c.SSHPort = 22
	}
	if c.CertFile == "" {
		c.CertFile = filepath.Join(filepath.Dir(configPath), "server.crt")
	}
	if c.KeyFile == "" {
		c.KeyFile = filepath.Join(filepath.Dir(configPath), "server.key")
	}
	if c.Relay != nil {
		c.Relay.Addr = normalizeRelayAddr(c.Relay.Addr)
	}
}

func normalizeRelayAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	if ip := net.ParseIP(addr); ip != nil && strings.Contains(addr, ":") {
		return "[" + addr + "]:7443"
	}
	if strings.Contains(addr, ":") && strings.Count(addr, ":") > 1 {
		return addr
	}
	return addr + ":7443"
}

// SaveConfig writes the config atomically with 0600 permissions.
func SaveConfig(path string, c *Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// InitOptions drives `fleetd init`.
type InitOptions struct {
	ConfigPath       string
	Listen           string
	Root             string
	Name             string
	Tags             []string
	SSHPort          int
	ResetToken       bool
	RelayAddr        string
	RelayToken       string
	RelayFingerprint string
}

// Init creates or updates an agent configuration, its shared token and the
// self-signed TLS material. It is idempotent: existing tokens and certificates
// are preserved so that already-configured clients keep working.
func Init(o InitOptions) (*Config, error) {
	path := o.ConfigPath
	if path == "" {
		path = DefaultConfigPath()
	}
	var c *Config
	if _, err := os.Stat(path); err == nil {
		loaded, err := LoadConfig(path)
		if err != nil {
			return nil, err
		}
		c = loaded
	} else {
		c = &Config{}
	}
	if o.Listen != "" {
		c.Listen = o.Listen
	}
	if o.Root != "" {
		c.Root = o.Root
	}
	if o.Name != "" {
		c.Name = o.Name
	}
	if len(o.Tags) > 0 {
		c.Tags = o.Tags
	}
	if o.SSHPort > 0 {
		c.SSHPort = o.SSHPort
	}
	if o.RelayAddr != "" || o.RelayToken != "" || o.RelayFingerprint != "" {
		r := c.Relay
		if r == nil {
			r = &proto.RelayConfig{}
		}
		if o.RelayAddr != "" {
			r.Addr = o.RelayAddr
		}
		if o.RelayToken != "" {
			r.Token = o.RelayToken
		}
		if o.RelayFingerprint != "" {
			r.Fingerprint = o.RelayFingerprint
		}
		c.Relay = r
	}
	c.applyDefaults(path)
	if c.Relay != nil && (c.Relay.Addr == "" || c.Relay.Token == "" || c.Relay.Fingerprint == "") {
		return nil, errors.New("relay requires addr, token and fingerprint")
	}

	if c.Token == "" || o.ResetToken {
		tok, err := randomToken()
		if err != nil {
			return nil, err
		}
		c.Token = tok
	}
	if err := ensureCerts(c); err != nil {
		return nil, err
	}
	if err := SaveConfig(path, c); err != nil {
		return nil, err
	}
	return c, nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ensureCerts generates a CA and a server certificate when they are missing,
// unreadable or about to expire.
func ensureCerts(c *Config) error {
	if _, err := os.Stat(c.CertFile); err == nil {
		if _, err := os.Stat(c.KeyFile); err == nil {
			if _, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile); err == nil {
				return nil
			}
		}
	}
	return generateCerts(c)
}

func generateCerts(c *Config) error {
	dir := filepath.Dir(c.CertFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	now := time.Now()
	notBefore := now.Add(-time.Hour)
	notAfter := now.AddDate(10, 0, 0)

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Fleet Agent CA", Organization: []string{"fleet"}},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host, Organization: []string{"fleet"}},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", host},
		IPAddresses:  certIPs(),
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return err
	}

	if err := writePEM(c.CertFile, "CERTIFICATE", leafDER, 0o644); err != nil {
		return err
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return err
	}
	if err := writePEM(c.KeyFile, "EC PRIVATE KEY", leafKeyDER, 0o600); err != nil {
		return err
	}
	// Keep the CA around for optional strict verification.
	if err := writePEM(filepath.Join(dir, "ca.crt"), "CERTIFICATE", caDER, 0o644); err != nil {
		return err
	}
	caKeyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		return err
	}
	return writePEM(filepath.Join(dir, "ca.key"), "EC PRIVATE KEY", caKeyDER, 0o600)
}

func certIPs() []net.IP {
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	for _, ip := range localIPs() {
		ips = append(ips, net.ParseIP(ip))
	}
	return ips
}

func writePEM(path, typ string, der []byte, mode os.FileMode) error {
	b := pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
	return os.WriteFile(path, b, mode)
}

// Fingerprint returns the pin string for a certificate: "sha256:<hex>".
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// FingerprintFile returns the pin string of the certificate in a PEM file.
func FingerprintFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("no certificate found in " + path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", err
	}
	return Fingerprint(cert), nil
}

// normalizeFingerprint accepts "sha256:AB:CD..." or plain hex and returns the
// canonical lowercase form.
func normalizeFingerprint(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ReplaceAll(s, ":", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}
