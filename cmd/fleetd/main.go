// Command fleetd is the fleet agent that runs on every managed host.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"fleet/internal/agent"
	"fleet/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "init":
		err = cmdInit(args)
	case "run":
		err = cmdRun(args)
	case "show":
		err = cmdShow(args)
	case "version", "-v", "--version":
		fmt.Println("fleetd", version.Version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleetd:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `fleetd %s - fleet agent (runs on every managed host)

Usage:
  fleetd init [flags]    Create config, token and TLS certificates
  fleetd run  [flags]    Run the agent (use systemd / Windows service in production)
  fleetd show [flags]    Print token, fingerprint and client setup command
  fleetd version

Init flags:
  -config PATH     config file (default %s, or $FLEETD_CONFIG)
  -listen ADDR     listen address (default 0.0.0.0:7443)
  -root DIR        file transfer root (default: your home directory)
  -name NAME       display name (default: hostname)
  -tags A,B        comma separated tags
  -ssh-port PORT   SSH port advertised to clients (default 22)
  -reset-token     generate a new shared token
`, version.Version, agent.DefaultConfigPath())
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	listen := fs.String("listen", "", "listen address")
	root := fs.String("root", "", "file transfer root")
	name := fs.String("name", "", "display name")
	tags := fs.String("tags", "", "comma separated tags")
	sshPort := fs.Int("ssh-port", 0, "SSH port")
	reset := fs.Bool("reset-token", false, "rotate the shared token")
	relayAddr := fs.String("relay-addr", "", "fleet-relay address host:port (NAT traversal)")
	relayToken := fs.String("relay-token", "", "fleet-relay token")
	relayFP := fs.String("relay-fingerprint", "", "fleet-relay certificate fingerprint")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = agent.DefaultConfigPath()
	}
	opts := agent.InitOptions{
		ConfigPath:       path,
		Listen:           *listen,
		Root:             *root,
		Name:             *name,
		Tags:             splitCSV(*tags),
		SSHPort:          *sshPort,
		ResetToken:       *reset,
		RelayAddr:        *relayAddr,
		RelayToken:       *relayToken,
		RelayFingerprint: *relayFP,
	}
	cfg, err := agent.Init(opts)
	if err != nil {
		return err
	}
	fp, err := agent.FingerprintFile(cfg.CertFile)
	if err != nil {
		return err
	}
	fmt.Printf("配置已写入: %s\n", path)
	fmt.Printf("监听地址:   %s\n", cfg.Listen)
	fmt.Printf("文件根目录: %s\n", cfg.Root)
	fmt.Printf("主机名称:   %s\n", cfg.Name)
	fmt.Printf("令牌:       %s\n", cfg.Token)
	fmt.Printf("证书指纹:   %s\n", fp)
	if cfg.Relay != nil {
		fmt.Printf("Relay:      %s (token %s, fingerprint %s)\n", cfg.Relay.Addr, cfg.Relay.Token, cfg.Relay.Fingerprint)
	}
	fmt.Println()
	fmt.Println("启动服务端:")
	fmt.Printf("  fleetd run -config %s\n", path)
	fmt.Println()
	fmt.Println("在笔记本客户端上添加:")
	fmt.Printf("  fleet add --name %s --addr <本机IP>:%s --token %s --user <SSH用户名>\n", cfg.Name, portOf(cfg.Listen), cfg.Token)
	return nil
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	verbose := fs.Bool("verbose", false, "log every request")
	service := fs.Bool("service", false, "run as a Windows service (set by the installer)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = agent.DefaultConfigPath()
	}
	cfg, err := agent.LoadConfig(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config %s not found; run `fleetd init` first", path)
		}
		return err
	}
	if *verbose {
		cfg.Verbose = true
	}

	serviceMode := *service || isWindowsService()
	logger := log.New(os.Stderr, "", log.LstdFlags)
	if serviceMode {
		// Windows services have no console: keep logs next to the config.
		if f, err := os.OpenFile(filepath.Join(filepath.Dir(path), "fleetd.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			defer f.Close()
			logger = log.New(f, "", log.LstdFlags)
		}
	}

	serve := func(ctx context.Context) error {
		srv, err := agent.NewServer(cfg, logger)
		if err != nil {
			return err
		}
		ln, err := srv.Listen()
		if err != nil {
			return err
		}
		fp, _ := agent.FingerprintFile(cfg.CertFile)
		logger.Printf("fleetd %s listening on %s (root %s, fingerprint %s)", version.Version, ln.Addr(), cfg.Root, fp)
		return srv.Serve(ctx, ln)
	}

	if serviceMode {
		return runAsWindowsService("FleetAgent", serve)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx)
}

func cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = agent.DefaultConfigPath()
	}
	cfg, err := agent.LoadConfig(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config %s not found; run `fleetd init` first", path)
		}
		return err
	}
	fp, err := agent.FingerprintFile(cfg.CertFile)
	if err != nil {
		return err
	}
	fmt.Printf("版本:     %s\n", version.Version)
	fmt.Printf("配置:     %s\n", path)
	fmt.Printf("名称:     %s\n", cfg.Name)
	fmt.Printf("监听:     %s\n", cfg.Listen)
	fmt.Printf("根目录:   %s\n", cfg.Root)
	fmt.Printf("令牌:     %s\n", cfg.Token)
	fmt.Printf("指纹:     %s\n", fp)
	if cfg.Relay != nil {
		fmt.Printf("Relay:    %s\n", cfg.Relay.Addr)
	}
	fmt.Println()
	fmt.Println("客户端添加命令（将 <IP>、<SSH用户名> 替换为本机实际值）:")
	fmt.Printf("  fleet add --name %s --addr <IP>:%s --token %s --user <SSH用户名> --fingerprint %s\n",
		cfg.Name, portOf(cfg.Listen), cfg.Token, fp)
	return nil
}

func portOf(listen string) string {
	i := strings.LastIndex(listen, ":")
	if i < 0 {
		return "7443"
	}
	return listen[i+1:]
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

// absPath is a small helper kept for clarity in error messages.
func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}
