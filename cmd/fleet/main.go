// Command fleet is the lightweight multi-host client (TUI + CLI).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"fleet/internal/client"
	"fleet/internal/proto"
	"fleet/internal/version"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "fleet:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := client.LoadConfig()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return client.RunTUI(cfg)
	}
	switch args[0] {
	case "tui":
		return client.RunTUI(cfg)
	case "ls", "list":
		return cmdList(cfg, args[1:])
	case "ping":
		return cmdPing(cfg, args[1:])
	case "info":
		return cmdInfo(cfg, args[1:])
	case "ssh":
		return cmdSSH(cfg, args[1:])
	case "relay-dial":
		return cmdRelayDial(args[1:])
	case "cp":
		return cmdCp(cfg, args[1:])
	case "add":
		return cmdAdd(cfg, args[1:])
	case "edit":
		return cmdEdit(cfg, args[1:])
	case "rm", "remove":
		return cmdRm(cfg, args[1:])
	case "hosts":
		return cmdHosts(cfg)
	case "version", "-v", "--version":
		fmt.Println("fleet", version.Version)
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		return fmt.Errorf("unknown command %q (see `fleet help`)", args[0])
	}
}

func usage() {
	fmt.Printf(`fleet %s - fast multi-host manager

Usage:
  fleet                         Interactive TUI (default)
  fleet ls [--json] [--offline] Probe all hosts and print a table
  fleet ping [name...]          Print online status and latency (exit 1 if any offline)
  fleet info <name>             Print full host info as JSON
  fleet ssh <name> [-- cmd...]  SSH into a host (execs system ssh)
  fleet cp <src> <dst>          Transfer files: local -> name:path or name:path -> local
  fleet add ...                 Add a host (see flags below)
  fleet edit <name> ...         Edit a host
  fleet rm <name>               Remove a host
  fleet hosts                   List configured hosts
  fleet version

Add flags:
  --name NAME        unique host name (e.g. home)
  --addr HOST:PORT   agent address (port defaults to 7443)
  --token TOKEN      agent shared token (printed by `+"`fleetd show`"+`)
  --user USER        SSH user (default: current user)
  --port PORT        SSH port (default 22)
  --key PATH         SSH private key (optional)
  --tags A,B         tags
  --note TEXT        note
  --fingerprint FP   pin the agent certificate (optional; TOFU otherwise)
  --timeout MS       probe timeout in milliseconds (default 1500)
  --relay-addr ADDR        fleet-relay address host:port (for NAT traversal)
  --relay-token TOKEN      fleet-relay token
  --relay-fingerprint FP   fleet-relay certificate fingerprint

Examples:
  fleet add --name home --addr 192.168.1.10:7443 --token <token> --user wk
  fleet ssh home -- uptime
  fleet cp ./app.tar.gz home:~/app/
  fleet cp home:/var/log/syslog ./syslog
  # cross-network via relay (--name must equal the agent's name):
  fleet add --name office --addr 10.0.0.5:7443 --token <agent-token> --user wk \
    --relay-addr relay.example.com:7443 --relay-token <relay-token> --relay-fingerprint sha256:...
`, version.Version)
}

func cmdList(cfg *client.Config, args []string) error {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	onlyOffline := fs.Bool("offline", false, "only show offline hosts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(cfg.Hosts) == 0 {
		fmt.Println("no hosts configured; add one with `fleet add --name ... --addr ... --token ...`")
		return nil
	}
	probes := client.ProbeAll(context.Background(), cfg.Hosts, 16)
	if *asJSON {
		type row struct {
			Name      string      `json:"name"`
			Addr      string      `json:"addr"`
			Online    bool        `json:"online"`
			LatencyMS float64     `json:"latency_ms"`
			Error     string      `json:"error,omitempty"`
			SSHUser   string      `json:"ssh_user,omitempty"`
			SSHPort   int         `json:"ssh_port"`
			Tags      []string    `json:"tags,omitempty"`
			Note      string      `json:"note,omitempty"`
			Info      *proto.Info `json:"info,omitempty"`
		}
		rows := make([]row, 0, len(cfg.Hosts))
		for i, h := range cfg.Hosts {
			p := probes[i]
			if *onlyOffline && p.Online {
				continue
			}
			r := row{
				Name:      h.Name,
				Addr:      h.Addr,
				Online:    p.Online,
				LatencyMS: float64(p.Latency.Microseconds()) / 1000,
				Error:     p.Err,
				SSHUser:   h.SSHUser,
				SSHPort:   h.SSHPort,
				Tags:      h.Tags,
				Note:      h.Note,
				Info:      p.Info,
			}
			rows = append(rows, r)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATUS\tLATENCY\tADDR\tHOSTNAME\tOS\tGPU\tLOAD\tMEM\tUPTIME\tAGENT")
	var errs []string
	shown := 0
	for i, h := range cfg.Hosts {
		p := probes[i]
		if *onlyOffline && p.Online {
			continue
		}
		shown++
		if p.Online && p.Info != nil {
			info := p.Info
			osName := client.ShortOS(info.Platform, info.OS)
			gpu := client.GPUSummaryWidth(info.GPUs, 40)
			switch {
			case !client.SupportsDetails(info):
				gpu = "旧版 agent"
			case gpu == "":
				gpu = "无"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%.2f\t%s\t%s\t%s\n",
				h.Name, "online", client.Latency(p.Latency), h.Addr, info.Hostname,
				client.Trim(osName, 26), gpu, info.Load1, client.MemPct(info.MemUsed, info.MemTotal), client.HumanUptime(info.UptimeSec), info.AgentVersion)
		} else {
			status := "offline"
			if p.Denied {
				status = "denied"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				h.Name, status, "-", h.Addr, "-", "-", "-", "-", "-", "-", "-")
			errs = append(errs, fmt.Sprintf("%s: %s", h.Name, p.Err))
		}
	}
	w.Flush()
	if shown == 0 {
		fmt.Println("no hosts matched")
	}
	for _, e := range errs {
		fmt.Fprintln(os.Stderr, "  ! "+e)
	}
	return nil
}

func cmdPing(cfg *client.Config, args []string) error {
	if len(cfg.Hosts) == 0 {
		return fmt.Errorf("no hosts configured")
	}
	var targets []client.Host
	if len(args) == 0 {
		targets = cfg.Hosts
	} else {
		for _, name := range args {
			h, err := cfg.Find(name)
			if err != nil {
				return err
			}
			targets = append(targets, *h)
		}
	}
	probes := client.ProbeAll(context.Background(), targets, 16)
	offline := 0
	for i, h := range targets {
		p := probes[i]
		if p.Online && p.Info != nil {
			fmt.Printf("%-16s online   %-8s %s\n", h.Name, client.Latency(p.Latency), p.Info.Hostname)
		} else {
			offline++
			status := "offline"
			if p.Denied {
				status = "denied"
			}
			fmt.Printf("%-16s %-8s %-8s %s\n", h.Name, status, "-", p.Err)
		}
	}
	if offline > 0 {
		return fmt.Errorf("%d of %d host(s) offline", offline, len(targets))
	}
	return nil
}

func cmdInfo(cfg *client.Config, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: fleet info <name>")
	}
	h, err := cfg.Find(args[0])
	if err != nil {
		return err
	}
	c := client.NewClient(*h)
	defer c.CloseIdleConnections()
	p := c.Probe(context.Background())
	if !p.Online {
		return fmt.Errorf("%s is offline: %s", h.Name, p.Err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(p.Info)
}

func cmdSSH(cfg *client.Config, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: fleet ssh <name> [-- command...]")
	}
	h, err := cfg.Find(args[0])
	if err != nil {
		return err
	}
	cmd := args[1:]
	if len(cmd) > 0 && cmd[0] == "--" {
		cmd = cmd[1:]
	}
	return client.ExecSSH(cfg, h, cmd)
}

// cmdRelayDial is the ProxyCommand backend used by ssh for relay hosts. It
// must keep stdout clean (only tunnel bytes); errors go to stderr via main.
func cmdRelayDial(args []string) error {
	fs := flag.NewFlagSet("relay-dial", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	host := fs.String("host", "", "host name")
	target := fs.String("target", "", "target port on the agent host")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *host == "" {
		return fmt.Errorf("usage: fleet relay-dial --host <name> [--target 22] [--config hosts.json]")
	}
	path := *config
	if path == "" {
		path = client.ConfigPath()
	}
	cfg, err := client.LoadConfigPath(path)
	if err != nil {
		return err
	}
	h, err := cfg.Find(*host)
	if err != nil {
		return err
	}
	if h.Relay == nil {
		return fmt.Errorf("host %s has no relay configured", h.Name)
	}
	t := *target
	if t == "" {
		t = strconv.Itoa(h.SSHPort)
	}
	conn, err := client.DialRelayTunnel(context.Background(), *h.Relay, h.Name, t, 8*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(os.Stdout, conn)
		done <- struct{}{}
	}()
	<-done
	_ = conn.Close()
	<-done
	return nil
}

func cmdCp(cfg *client.Config, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: fleet cp <local> <name:path>  |  fleet cp <name:path> <local>")
	}
	srcHost, srcPath, srcRemote := splitRemote(cfg, args[0])
	dstHost, dstPath, dstRemote := splitRemote(cfg, args[1])
	switch {
	case srcRemote && dstRemote:
		return fmt.Errorf("remote-to-remote copy is not supported; use `fleet ssh` on one side")
	case !srcRemote && !dstRemote:
		return fmt.Errorf("one side must be <host>:<path> (host must be configured)")
	case srcRemote:
		c := client.NewClient(*srcHost)
		defer c.CloseIdleConnections()
		dest, n, err := c.Download(context.Background(), srcPath, expandLocal(dstPath), progressPrinter())
		if err != nil {
			return err
		}
		fmt.Printf("downloaded %s -> %s\n", client.HumanBytes(uint64(n)), dest)
		return nil
	default:
		local := expandLocal(srcPath)
		fi, err := os.Stat(local)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return fmt.Errorf("uploading directories is not supported; archive it first")
		}
		c := client.NewClient(*dstHost)
		defer c.CloseIdleConnections()
		res, err := c.Upload(context.Background(), local, dstPath, progressPrinter())
		if err != nil {
			return err
		}
		fmt.Printf("uploaded %s -> %s:%s\n", client.HumanBytes(uint64(res.Size)), dstHost.Name, res.Path)
		return nil
	}
}

func progressPrinter() client.Progress {
	var last time.Time
	var lastDone int64 = -1
	return func(done, total int64) {
		if done == lastDone {
			return
		}
		if total > 0 && done < total && time.Since(last) < 120*time.Millisecond {
			return
		}
		last = time.Now()
		lastDone = done
		if total > 0 {
			fmt.Fprintf(os.Stderr, "\r  %3.0f%%  %s / %s   ", float64(done)/float64(total)*100, client.HumanBytes(uint64(done)), client.HumanBytes(uint64(total)))
			if done >= total {
				fmt.Fprintln(os.Stderr)
			}
		} else {
			fmt.Fprintf(os.Stderr, "\r  %s   ", client.HumanBytes(uint64(done)))
		}
	}
}

func splitRemote(cfg *client.Config, s string) (*client.Host, string, bool) {
	i := strings.Index(s, ":")
	if i <= 0 {
		return nil, s, false
	}
	h, err := cfg.Find(s[:i])
	if err != nil {
		return nil, s, false
	}
	return h, s[i+1:], true
}

func expandLocal(p string) string {
	p = strings.TrimSpace(p)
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

func cmdAdd(cfg *client.Config, args []string) error {
	fs := flag.NewFlagSet("add", flag.ExitOnError)
	name := fs.String("name", "", "host name")
	addr := fs.String("addr", "", "agent address host:port")
	token := fs.String("token", "", "agent token")
	user := fs.String("user", "", "SSH user")
	port := fs.Int("port", 22, "SSH port")
	key := fs.String("key", "", "SSH private key path")
	tags := fs.String("tags", "", "comma separated tags")
	note := fs.String("note", "", "note")
	fp := fs.String("fingerprint", "", "pinned certificate fingerprint")
	timeout := fs.Int("timeout", 1500, "probe timeout in ms")
	relayAddr := fs.String("relay-addr", "", "fleet-relay address host:port (NAT traversal)")
	relayToken := fs.String("relay-token", "", "fleet-relay token")
	relayFP := fs.String("relay-fingerprint", "", "fleet-relay certificate fingerprint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" || *addr == "" || *token == "" {
		return fmt.Errorf("--name, --addr and --token are required")
	}
	if err := cfg.ValidateName(*name, -1); err != nil {
		return err
	}
	h := client.Host{
		Name:        strings.TrimSpace(*name),
		Addr:        client.NormalizeAddr(*addr),
		Token:       strings.TrimSpace(*token),
		SSHUser:     strings.TrimSpace(*user),
		SSHPort:     *port,
		SSHKey:      strings.TrimSpace(*key),
		Tags:        splitCSV(*tags),
		Note:        strings.TrimSpace(*note),
		Fingerprint: strings.TrimSpace(*fp),
		TimeoutMS:   *timeout,
	}
	if h.SSHPort < 1 || h.SSHPort > 65535 {
		return fmt.Errorf("--port must be between 1 and 65535")
	}
	if h.TimeoutMS < 100 {
		h.TimeoutMS = 100
	}
	if strings.TrimSpace(*relayAddr) != "" {
		if strings.TrimSpace(*relayToken) == "" || strings.TrimSpace(*relayFP) == "" {
			return fmt.Errorf("--relay-addr requires --relay-token and --relay-fingerprint")
		}
		h.Relay = &proto.RelayConfig{
			Addr:        client.NormalizeAddr(*relayAddr),
			Token:       strings.TrimSpace(*relayToken),
			Fingerprint: strings.TrimSpace(*relayFP),
		}
	}
	c := client.NewClient(h)
	p := c.Probe(context.Background())
	c.CloseIdleConnections()
	if p.Online {
		if h.Fingerprint == "" {
			h.Fingerprint = p.Pin
		}
	} else {
		fmt.Fprintf(os.Stderr, "warning: could not verify %s: %s\n", h.Name, p.Err)
		fmt.Fprintln(os.Stderr, "saved anyway; check it with `fleet ping "+h.Name+"` once the agent is running")
	}
	cfg.Hosts = append(cfg.Hosts, h)
	if err := cfg.Save(); err != nil {
		return err
	}
	if _, err := cfg.WriteSSHConfig(); err != nil {
		return err
	}
	if p.Online {
		fmt.Printf("added %s (%s) online in %s\n", h.Name, h.Addr, client.Latency(p.Latency))
		if p.Info != nil {
			fmt.Printf("  host: %s  os: %s  fingerprint: %s\n", p.Info.Hostname, platformString(p.Info), h.Fingerprint)
		}
	} else {
		fmt.Printf("added %s (%s) (offline)\n", h.Name, h.Addr)
	}
	return nil
}

func cmdEdit(cfg *client.Config, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: fleet edit <name> [--addr ...] [--token ...] ...")
	}
	name := args[0]
	idx := -1
	for i := range cfg.Hosts {
		if strings.EqualFold(cfg.Hosts[i].Name, name) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("host %q not found", name)
	}
	fs := flag.NewFlagSet("edit", flag.ExitOnError)
	newName := fs.String("name", "", "rename host")
	addr := fs.String("addr", "", "agent address host:port")
	token := fs.String("token", "", "agent token")
	user := fs.String("user", "", "SSH user")
	port := fs.Int("port", 0, "SSH port")
	key := fs.String("key", "", "SSH private key path")
	tags := fs.String("tags", "", "comma separated tags")
	note := fs.String("note", "", "note")
	fp := fs.String("fingerprint", "", "pinned certificate fingerprint")
	timeout := fs.Int("timeout", 0, "probe timeout in ms")
	relayAddr := fs.String("relay-addr", "", "fleet-relay address host:port (empty disables relay)")
	relayToken := fs.String("relay-token", "", "fleet-relay token")
	relayFP := fs.String("relay-fingerprint", "", "fleet-relay certificate fingerprint")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	h := cfg.Hosts[idx]
	if set["name"] {
		if err := cfg.ValidateName(*newName, idx); err != nil {
			return err
		}
		h.Name = strings.TrimSpace(*newName)
	}
	if set["addr"] {
		na := client.NormalizeAddr(*addr)
		if na != h.Addr {
			h.Addr = na
			if !set["fingerprint"] {
				h.Fingerprint = ""
			}
		}
	}
	if set["token"] {
		h.Token = strings.TrimSpace(*token)
	}
	if set["user"] {
		h.SSHUser = strings.TrimSpace(*user)
	}
	if set["port"] {
		if *port < 1 || *port > 65535 {
			return fmt.Errorf("--port must be between 1 and 65535")
		}
		h.SSHPort = *port
	}
	if set["key"] {
		h.SSHKey = strings.TrimSpace(*key)
	}
	if set["tags"] {
		h.Tags = splitCSV(*tags)
	}
	if set["note"] {
		h.Note = strings.TrimSpace(*note)
	}
	if set["fingerprint"] {
		h.Fingerprint = strings.TrimSpace(*fp)
	}
	if set["timeout"] {
		if *timeout < 100 {
			*timeout = 100
		}
		h.TimeoutMS = *timeout
	}
	if set["relay-addr"] || set["relay-token"] || set["relay-fingerprint"] {
		r := h.Relay
		if r == nil {
			r = &proto.RelayConfig{}
		} else {
			cp := *r
			r = &cp
		}
		if set["relay-addr"] {
			r.Addr = client.NormalizeAddr(*relayAddr)
		}
		if set["relay-token"] {
			r.Token = strings.TrimSpace(*relayToken)
		}
		if set["relay-fingerprint"] {
			r.Fingerprint = strings.TrimSpace(*relayFP)
		}
		if r.Addr == "" {
			h.Relay = nil
		} else {
			if r.Token == "" || r.Fingerprint == "" {
				return fmt.Errorf("relay requires --relay-addr, --relay-token and --relay-fingerprint")
			}
			h.Relay = r
		}
	}
	cfg.Hosts[idx] = h
	c := client.NewClient(h)
	p := c.Probe(context.Background())
	c.CloseIdleConnections()
	if p.Online && h.Fingerprint == "" {
		h.Fingerprint = p.Pin
		cfg.Hosts[idx] = h
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	if _, err := cfg.WriteSSHConfig(); err != nil {
		return err
	}
	if p.Online {
		fmt.Printf("updated %s (%s) online in %s\n", h.Name, h.Addr, client.Latency(p.Latency))
	} else {
		fmt.Printf("updated %s (%s); currently offline: %s\n", h.Name, h.Addr, p.Err)
	}
	return nil
}

func cmdRm(cfg *client.Config, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: fleet rm <name>")
	}
	if err := cfg.Remove(args[0]); err != nil {
		return err
	}
	if _, err := cfg.WriteSSHConfig(); err != nil {
		return err
	}
	fmt.Println("removed", args[0])
	return nil
}

func cmdHosts(cfg *client.Config) error {
	if len(cfg.Hosts) == 0 {
		fmt.Println("no hosts configured")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tADDR\tSSH USER\tSSH PORT\tRELAY\tTAGS\tNOTE")
	for _, h := range cfg.Hosts {
		user := h.SSHUser
		if user == "" {
			user = "(current)"
		}
		relay := "-"
		if h.Relay != nil {
			relay = h.Relay.Addr
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", h.Name, h.Addr, user, h.SSHPort, relay, strings.Join(h.Tags, ","), h.Note)
	}
	return w.Flush()
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func platformString(info *proto.Info) string {
	if info.Platform != "" {
		return info.Platform
	}
	return info.OS
}
