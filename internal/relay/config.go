// Package relay implements fleet-relay: a small public rendezvous/TCP relay
// that lets agents and clients behind NAT reach each other through outbound
// connections. It only forwards bytes; agent TLS and SSH remain end-to-end.
package relay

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
	"time"
)

// Config is the relay server configuration.
type Config struct {
	Listen   string `json:"listen"`
	Token    string `json:"token"`
	CertFile string `json:"cert"`
	KeyFile  string `json:"key"`
}

// DefaultConfigPath returns $FLEET_RELAY_CONFIG or <user config dir>/fleet/relay.json.
func DefaultConfigPath() string {
	if p := os.Getenv("FLEET_RELAY_CONFIG"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "fleet", "relay.json")
}

// LoadConfig reads a relay config.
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
	if c.CertFile == "" {
		c.CertFile = filepath.Join(filepath.Dir(configPath), "relay.crt")
	}
	if c.KeyFile == "" {
		c.KeyFile = filepath.Join(filepath.Dir(configPath), "relay.key")
	}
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

// InitOptions drives `fleet-relay init`.
type InitOptions struct {
	ConfigPath string
	Listen     string
	ResetToken bool
}

// Init creates or updates a relay config and its TLS certificate. It is
// idempotent: an existing token and certificate are preserved.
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
	c.applyDefaults(path)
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

func ensureCerts(c *Config) error {
	if _, err := os.Stat(c.CertFile); err == nil {
		if _, err := os.Stat(c.KeyFile); err == nil {
			if _, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile); err == nil {
				return nil
			}
		}
	}
	return generateCert(c)
}

func generateCert(c *Config) error {
	if err := os.MkdirAll(filepath.Dir(c.CertFile), 0o755); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "Fleet Relay", Organization: []string{"fleet"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", host},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	if err := writePEM(c.CertFile, "CERTIFICATE", der, 0o644); err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	return writePEM(c.KeyFile, "EC PRIVATE KEY", keyDER, 0o600)
}

func writePEM(path, typ string, der []byte, mode os.FileMode) error {
	b := pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
	return os.WriteFile(path, b, mode)
}

// Fingerprint returns "sha256:<hex>" for a certificate.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// FingerprintFile returns the pin string of a PEM certificate file.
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
