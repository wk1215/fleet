// Package client implements the fleet client: host inventory, probing, file
// transfer and the SSH launcher.
package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"fleet/internal/proto"
)

// Host is one managed machine.
type Host struct {
	Name        string             `json:"name"`
	Addr        string             `json:"addr"`
	Token       string             `json:"token"`
	Fingerprint string             `json:"fingerprint,omitempty"`
	SSHUser     string             `json:"ssh_user,omitempty"`
	SSHPort     int                `json:"ssh_port,omitempty"`
	SSHKey      string             `json:"ssh_key,omitempty"`
	SSHExtra    []string           `json:"ssh_extra,omitempty"`
	Tags        []string           `json:"tags,omitempty"`
	Note        string             `json:"note,omitempty"`
	TimeoutMS   int                `json:"timeout_ms,omitempty"`
	AliasName   string             `json:"alias_name,omitempty"`
	Relay       *proto.RelayConfig `json:"relay,omitempty"`
}

// Config is the client inventory.
type Config struct {
	Hosts       []Host `json:"hosts"`
	RefreshSec  int    `json:"refresh_sec,omitempty"`
	DownloadDir string `json:"download_dir,omitempty"`
	Sort        string `json:"sort,omitempty"`

	dir string
}

// DefaultDir returns the fleet config directory.
func DefaultDir() string {
	if d := os.Getenv("FLEET_CONFIG_DIR"); d != "" {
		return d
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "fleet")
}

// ConfigPath returns the inventory path.
func ConfigPath() string {
	if p := os.Getenv("FLEET_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(DefaultDir(), "hosts.json")
}

// LoadConfig reads the inventory. A missing file yields an empty config.
func LoadConfig() (*Config, error) {
	return LoadConfigPath(ConfigPath())
}

// LoadConfigPath reads the inventory from an explicit path.
func LoadConfigPath(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{dir: filepath.Dir(path)}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c.dir = filepath.Dir(path)
	c.normalize()
	return &c, nil
}

func (c *Config) normalize() {
	if c.RefreshSec <= 0 {
		c.RefreshSec = 10
	}
	if c.Sort == "" {
		c.Sort = "name"
	}
	used := make(map[string]bool, len(c.Hosts))
	for i := range c.Hosts {
		h := &c.Hosts[i]
		if h.SSHPort == 0 {
			h.SSHPort = 22
		}
		if h.TimeoutMS <= 0 {
			h.TimeoutMS = 1500
		}
		h.Addr = NormalizeAddr(h.Addr)
		if h.Relay != nil {
			h.Relay.Addr = NormalizeAddr(h.Relay.Addr)
		}
		base := aliasFor(h.Name)
		alias := base
		for k := 2; used[alias]; k++ {
			alias = base + "-" + strconv.Itoa(k)
		}
		used[alias] = true
		h.AliasName = alias
	}
}

// NormalizeAddr appends the default agent port when it is missing.
func NormalizeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	// Bare IPv6 like ::1 needs brackets.
	if ip := net.ParseIP(addr); ip != nil && strings.Contains(addr, ":") {
		return "[" + addr + "]:7443"
	}
	if strings.Contains(addr, ":") && strings.Count(addr, ":") > 1 {
		// Possibly IPv6 with port but malformed; leave as is for a clear error.
		return addr
	}
	return addr + ":7443"
}

// Save writes the inventory atomically with 0600 permissions.
func (c *Config) Save() error {
	if c.dir == "" {
		c.dir = filepath.Dir(ConfigPath())
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	c.normalize()
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	path := ConfigPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Dir returns the config directory.
func (c *Config) Dir() string {
	if c.dir == "" {
		c.dir = filepath.Dir(ConfigPath())
	}
	return c.dir
}

// Find returns the host with the given name (case-insensitive).
func (c *Config) Find(name string) (*Host, error) {
	for i := range c.Hosts {
		if strings.EqualFold(c.Hosts[i].Name, name) {
			return &c.Hosts[i], nil
		}
	}
	return nil, fmt.Errorf("host %q not found (see `fleet hosts`)", name)
}

// Remove deletes a host by name.
func (c *Config) Remove(name string) error {
	for i := range c.Hosts {
		if strings.EqualFold(c.Hosts[i].Name, name) {
			c.Hosts = append(c.Hosts[:i], c.Hosts[i+1:]...)
			return c.Save()
		}
	}
	return fmt.Errorf("host %q not found", name)
}

// ValidateName checks that a name is unique and usable.
func (c *Config) ValidateName(name string, exceptIndex int) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("name is required")
	}
	for i := range c.Hosts {
		if i == exceptIndex {
			continue
		}
		if strings.EqualFold(c.Hosts[i].Name, name) {
			return fmt.Errorf("host %q already exists", name)
		}
	}
	return nil
}

// SortHosts orders hosts in place by the requested key.
func (c *Config) SortHosts(key string) {
	switch key {
	case "latency":
		// The TUI keeps latency in HostState, so it sorts there.
	case "addr":
		sort.SliceStable(c.Hosts, func(i, j int) bool { return c.Hosts[i].Addr < c.Hosts[j].Addr })
	default:
		sort.SliceStable(c.Hosts, func(i, j int) bool {
			return strings.ToLower(c.Hosts[i].Name) < strings.ToLower(c.Hosts[j].Name)
		})
	}
}

// Alias is the SSH config alias for a host.
func (h *Host) Alias() string {
	if h.AliasName != "" {
		return h.AliasName
	}
	return aliasFor(h.Name)
}

func aliasFor(name string) string {
	var b strings.Builder
	b.WriteString("fleet-")
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "fleet" {
		s = "fleet-host"
	}
	return s
}

// SSHConfigPath returns the generated ssh config path.
func (c *Config) SSHConfigPath() string { return filepath.Join(c.Dir(), "ssh_config") }

// KnownHostsPath returns the private known_hosts path.
func (c *Config) KnownHostsPath() string { return filepath.Join(c.Dir(), "known_hosts") }

// ControlPath returns the ssh multiplex socket pattern (unix only).
func (c *Config) ControlPath() string { return filepath.Join(c.Dir(), "cm", "%C") }

// WriteSSHConfig generates a dedicated ssh config. Keeping fleet separate from
// ~/.ssh/config means no interference with the user's own setup, and lets us
// enable low-latency options (multiplexing, no GSSAPI, no compression).
func (c *Config) WriteSSHConfig() (string, error) {
	dir := c.Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	cmDir := filepath.Join(dir, "cm")
	if err := os.MkdirAll(cmDir, 0o700); err != nil {
		return "", err
	}
	kh := filepath.ToSlash(c.KnownHostsPath())
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "fleet"
	}
	cfgPath, _ := filepath.Abs(ConfigPath())
	var b strings.Builder
	b.WriteString("# Generated by fleet. Do not edit; run `fleet ssh` or restart the TUI to regenerate.\n\n")
	for i := range c.Hosts {
		h := &c.Hosts[i]
		if h.Addr == "" {
			continue
		}
		host, _ := splitHostPort(h.Addr, "7443")
		b.WriteString("Host " + h.Alias() + "\n")
		if h.Relay != nil {
			// The real connection goes through fleet-relay; HostName is only
			// the known_hosts key so it stays stable across networks.
			b.WriteString("  HostName " + sshQuote(h.Alias()) + "\n")
			b.WriteString("  ProxyCommand " + proxyCommand(exe, cfgPath, h.Name, h.SSHPort) + "\n")
		} else {
			b.WriteString("  HostName " + sshQuote(host) + "\n")
		}
		if h.SSHPort > 0 && h.SSHPort != 22 {
			b.WriteString("  Port " + strconv.Itoa(h.SSHPort) + "\n")
		}
		if h.SSHUser != "" {
			b.WriteString("  User " + sshQuote(h.SSHUser) + "\n")
		}
		if h.SSHKey != "" {
			b.WriteString("  IdentityFile " + sshQuote(expandHome(h.SSHKey)) + "\n")
			b.WriteString("  IdentitiesOnly yes\n")
		}
		b.WriteString("  StrictHostKeyChecking accept-new\n")
		b.WriteString("  UserKnownHostsFile " + sshQuote(kh) + "\n")
		b.WriteString("  ConnectTimeout 4\n")
		b.WriteString("  ServerAliveInterval 20\n")
		b.WriteString("  ServerAliveCountMax 3\n")
		b.WriteString("  TCPKeepAlive yes\n")
		b.WriteString("  Compression no\n")
		b.WriteString("  GSSAPIAuthentication no\n")
		b.WriteString("  LogLevel ERROR\n")
		if runtime.GOOS != "windows" {
			b.WriteString("  ControlMaster auto\n")
			b.WriteString("  ControlPath " + sshQuote(c.ControlPath()) + "\n")
			b.WriteString("  ControlPersist 15m\n")
		}
		for _, extra := range h.SSHExtra {
			extra = strings.TrimSpace(extra)
			if extra == "" {
				continue
			}
			b.WriteString("  " + extra + "\n")
		}
		b.WriteString("\n")
	}
	path := c.SSHConfigPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}

func splitHostPort(addr, defPort string) (string, string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, defPort
	}
	return host, port
}

func proxyCommand(exe, cfg, host string, port int) string {
	if port <= 0 {
		port = 22
	}
	return strings.Join([]string{
		shellQuote(exe),
		"relay-dial",
		"--config", shellQuote(cfg),
		"--host", shellQuote(host),
		"--target", strconv.Itoa(port),
	}, " ")
}

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sshQuote(s string) string {
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
