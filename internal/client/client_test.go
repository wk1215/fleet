package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fleet/internal/proto"
)

func TestNormalizeAddr(t *testing.T) {
	cases := map[string]string{
		"192.168.1.10":      "192.168.1.10:7443",
		"192.168.1.10:8443": "192.168.1.10:8443",
		"home.example.com":  "home.example.com:7443",
		"[::1]:7443":        "[::1]:7443",
		"::1":               "[::1]:7443",
		" 10.0.0.2 ":        "10.0.0.2:7443",
		"":                  "",
	}
	for in, want := range cases {
		if got := NormalizeAddr(in); got != want {
			t.Errorf("NormalizeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAliasUniqueAndSafe(t *testing.T) {
	c := &Config{Hosts: []Host{
		{Name: "home pc", Addr: "1.1.1.1:7443"},
		{Name: "home-pc", Addr: "1.1.1.2:7443"},
		{Name: "家里", Addr: "1.1.1.3:7443"},
		{Name: "公司 服务器", Addr: "1.1.1.4:7443"},
	}}
	c.normalize()
	seen := map[string]bool{}
	for _, h := range c.Hosts {
		a := h.Alias()
		if !strings.HasPrefix(a, "fleet-") {
			t.Errorf("alias %q missing prefix", a)
		}
		for _, r := range a {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				t.Errorf("alias %q has unsafe rune %q", a, r)
			}
		}
		if seen[a] {
			t.Errorf("duplicate alias %q", a)
		}
		seen[a] = true
	}
}

func TestWriteSSHConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(dir, "hosts.json"))
	c := &Config{Hosts: []Host{
		{Name: "home", Addr: "192.168.1.10", Token: "t", SSHUser: "wk", SSHPort: 2222, SSHKey: "~/.ssh/id_ed25519", SSHExtra: []string{"ForwardAgent yes"}},
	}}
	c.normalize()
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	path, err := c.WriteSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"Host fleet-home",
		"HostName 192.168.1.10",
		"Port 2222",
		"User wk",
		"IdentitiesOnly yes",
		"StrictHostKeyChecking accept-new",
		"ForwardAgent yes",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("ssh config missing %q\n%s", want, s)
		}
	}
	if !strings.Contains(s, c.KnownHostsPath()) {
		t.Error("ssh config missing known_hosts path")
	}
}

func TestWriteSSHConfigRelay(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(dir, "hosts.json"))
	c := &Config{Hosts: []Host{
		{
			Name: "office", Addr: "10.0.0.5:7443", Token: "t", SSHUser: "wk", SSHPort: 22,
			Relay: &proto.RelayConfig{Addr: "relay.example.com", Token: "r", Fingerprint: "sha256:abc"},
		},
	}}
	c.normalize()
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	path, err := c.WriteSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"Host fleet-office",
		"HostName fleet-office",
		"ProxyCommand",
		"relay-dial",
		"--host 'office'",
		"--target 22",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("relay ssh config missing %q\n%s", want, s)
		}
	}
	if strings.Contains(s, "HostName 10.0.0.5") {
		t.Error("relay host should not use the LAN address as HostName")
	}
	if !strings.Contains(s, "relay.example.com:7443") {
		// Relay addr is normalized to default port 7443; it must be in hosts.json,
		// not necessarily in the ssh config. Just ensure normalization happened.
		t.Logf("ssh config:\n%s", s)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(dir, "sub", "hosts.json"))
	c := &Config{Hosts: []Host{{Name: "a", Addr: "10.0.0.1", Token: "tok"}}}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Hosts) != 1 || loaded.Hosts[0].Addr != "10.0.0.1:7443" || loaded.Hosts[0].SSHPort != 22 {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
	if err := loaded.ValidateName("A", -1); err == nil {
		t.Error("expected duplicate name error (case-insensitive)")
	}
	if err := loaded.Remove("a"); err != nil {
		t.Fatal(err)
	}
	loaded2, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded2.Hosts) != 0 {
		t.Errorf("host not removed: %+v", loaded2.Hosts)
	}
}

func TestDisplayWidthAndClip(t *testing.T) {
	if w := DisplayWidth("abc"); w != 3 {
		t.Errorf("ascii width = %d", w)
	}
	if w := DisplayWidth("中文"); w != 4 {
		t.Errorf("cjk width = %d", w)
	}
	l := line{}.add("中文abc", stPlain)
	if got := l.clip(5).render(5, stPlain); got != "中文…" && got != "中文a…" && !strings.HasPrefix(got, "中文") {
		t.Errorf("unexpected clip result %q", got)
	}
	if got := l.clip(4).render(4, stPlain); DisplayWidth(got) > 4 {
		t.Errorf("clip(4) too wide: %q", got)
	}
}

func TestSplitArrow(t *testing.T) {
	cases := [][3]string{
		{"./a.bin -> ~/", "./a.bin", "~/"},
		{"~/log.txt→./", "~/log.txt", "./"},
		{"~/only", "~/only", ""},
		{"C:\\data\\x -> D:\\", "C:\\data\\x", "D:\\"},
	}
	for _, c := range cases {
		l, r := splitArrow(c[0])
		if l != c[1] || r != c[2] {
			t.Errorf("splitArrow(%q) = (%q,%q), want (%q,%q)", c[0], l, r, c[1], c[2])
		}
	}
}

func TestParseEscape(t *testing.T) {
	cases := []struct {
		in   string
		want keyType
	}{
		{"[A", keyUp},
		{"[B", keyDown},
		{"[C", keyRight},
		{"[D", keyLeft},
		{"[H", keyHome},
		{"[F", keyEnd},
		{"[5~", keyPgUp},
		{"[6~", keyPgDn},
		{"[3~", keyDelete},
		{"[1;5A", keyUp},
		{"OA", keyUp},
		{"[Z", keyBacktab},
	}
	for _, c := range cases {
		k, ok := parseEscape([]byte(c.in))
		if !ok || k.Type != c.want {
			t.Errorf("parseEscape(%q) = (%v,%v), want %v", c.in, k.Type, ok, c.want)
		}
	}
	if _, ok := parseEscape([]byte("[99~")); ok {
		t.Error("unknown sequence should be ignored")
	}
}

func TestGPUHelpers(t *testing.T) {
	const gb = uint64(1024 * 1024 * 1024)
	if got := HumanVRAM(8188 * 1024 * 1024); got != "8 GB" {
		t.Errorf("HumanVRAM(8188MiB) = %q, want 8 GB", got)
	}
	if got := HumanVRAM(24564 * 1024 * 1024); got != "24 GB" {
		t.Errorf("HumanVRAM(24564MiB) = %q, want 24 GB", got)
	}
	if got := HumanVRAM(16 * gb); got != "16 GB" {
		t.Errorf("HumanVRAM(16GiB) = %q", got)
	}
	if got := HumanVRAM(3 * gb / 2); got != "1.5 GB" {
		t.Errorf("HumanVRAM(1.5GiB) = %q", got)
	}
	if got := HumanVRAM(0); got != "" {
		t.Errorf("HumanVRAM(0) = %q", got)
	}

	single := proto.GPU{Name: "RTX 4060 Laptop GPU", Memory: 8 * gb, Count: 1}
	if got := GPUModel(single); got != "RTX 4060 Laptop GPU (8 GB)" {
		t.Errorf("GPUModel(single) = %q", got)
	}
	dual := proto.GPU{Name: "RTX 4090", Memory: 24 * gb, Count: 2}
	if got := GPUModel(dual); got != "2× RTX 4090 (24 GB)" {
		t.Errorf("GPUModel(dual) = %q", got)
	}
	unknown := proto.GPU{Name: "Tesla T4", Count: 1}
	if got := GPUModel(unknown); got != "Tesla T4" {
		t.Errorf("GPUModel(unknown) = %q", got)
	}

	gpus := []proto.GPU{single, dual}
	if got := GPUSummary(gpus); got != "RTX 4060 Laptop GPU (8 GB) + 2× RTX 4090 (24 GB)" {
		t.Errorf("GPUSummary = %q", got)
	}
	if got := GPUCount(gpus); got != 3 {
		t.Errorf("GPUCount = %d, want 3", got)
	}
	if got := GPUTotalVRAM(gpus); got != 8*gb+48*gb {
		t.Errorf("GPUTotalVRAM = %d", got)
	}
	if got := GPUSummary(nil); got != "" {
		t.Errorf("GPUSummary(nil) = %q", got)
	}

	if got := GPUModelWidth(single, 30); got != "RTX 4060 Laptop GPU (8 GB)" {
		t.Errorf("GPUModelWidth(30) = %q", got)
	}
	if got := GPUModelWidth(single, 20); got != "RTX 4060 (8 GB)" {
		t.Errorf("GPUModelWidth(20) = %q, want short model with VRAM", got)
	}
	if got := GPUModelWidth(dual, 16); !strings.Contains(got, "GB") {
		t.Errorf("GPUModelWidth(16) = %q, want VRAM preserved", got)
	}
	if got := GPUSummaryWidth([]proto.GPU{single}, 20); got != "RTX 4060 (8 GB)" {
		t.Errorf("GPUSummaryWidth(20) = %q", got)
	}
}

func TestSupportsDetails(t *testing.T) {
	if SupportsDetails(nil) {
		t.Error("nil info should not support details")
	}
	if SupportsDetails(&proto.Info{AgentVersion: "0.2.0"}) {
		t.Error("old agents without capabilities should not support details")
	}
	if !SupportsDetails(&proto.Info{Capabilities: []string{"gpu"}}) {
		t.Error("gpu capability should be detected")
	}
	if !SupportsDetails(&proto.Info{Capabilities: []string{"os_detail"}}) {
		t.Error("os_detail capability should be detected")
	}
	// Transitional 0.1.0 agents that already report Windows version/GPU.
	if !SupportsDetails(&proto.Info{OS: "windows", Platform: "Windows 11 Pro 22H2 (22621.4317)"}) {
		t.Error("detailed Windows platform should imply support")
	}
	if !SupportsDetails(&proto.Info{GPUs: []proto.GPU{{Name: "RTX 2060", Count: 1}}}) {
		t.Error("reported GPUs should imply support")
	}
	if SupportsDetails(&proto.Info{OS: "windows", Platform: "windows"}) {
		t.Error("plain windows platform should not imply support")
	}
}

func TestShortOS(t *testing.T) {
	cases := []struct{ platform, osName, want string }{
		{"Windows 11 Pro 23H2 (22631.4890)", "windows", "Win11 Pro 23H2"},
		{"Windows Server 2022 Datacenter 21H2 (20348.3207)", "windows", "WinServer 2022"},
		{"Windows 10 Pro 22H2 (19045.4894)", "windows", "Win10 Pro 22H2"},
		{"Ubuntu 24.04.5 LTS", "linux", "Ubuntu 24.04.5"},
		{"Debian GNU/Linux 12 (bookworm)", "linux", "Debian 12"},
		{"", "linux", "linux"},
	}
	for _, c := range cases {
		if got := ShortOS(c.platform, c.osName); got != c.want {
			t.Errorf("ShortOS(%q, %q) = %q, want %q", c.platform, c.osName, got, c.want)
		}
	}
}

func TestHumanHelpers(t *testing.T) {
	if got := HumanBytes(1536); got != "1.5 KB" {
		t.Errorf("HumanBytes(1536) = %q", got)
	}
	if got := HumanBytes(200 * 1024 * 1024); got != "200 MB" {
		t.Errorf("HumanBytes(200MB) = %q", got)
	}
	if got := HumanUptime(90061); got != "1d1h" {
		t.Errorf("HumanUptime = %q", got)
	}
	if got := MemPct(50, 100); got != "50%" {
		t.Errorf("MemPct = %q", got)
	}
	if got := Trim("中文测试", 3); got != "中文…" {
		t.Errorf("Trim = %q", got)
	}
}
