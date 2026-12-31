// Command fleet-relay is a small public rendezvous/TCP relay that lets fleet
// agents and clients behind NAT reach each other via outbound connections.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"fleet/internal/relay"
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
		fmt.Println("fleet-relay", version.Version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleet-relay:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `fleet-relay %s - public relay for fleet (NAT traversal)

Usage:
  fleet-relay init [flags]   Create config, token and TLS certificate
  fleet-relay run  [flags]   Run the relay (put it on a VPS with a public IP)
  fleet-relay show [flags]   Print token, fingerprint and setup examples
  fleet-relay version

Init flags:
  -config PATH     config file (default %s, or $FLEET_RELAY_CONFIG)
  -listen ADDR     listen address (default 0.0.0.0:7443)
  -reset-token     generate a new relay token
`, version.Version, relay.DefaultConfigPath())
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	listen := fs.String("listen", "", "listen address")
	reset := fs.Bool("reset-token", false, "rotate token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = relay.DefaultConfigPath()
	}
	cfg, err := relay.Init(relay.InitOptions{ConfigPath: path, Listen: *listen, ResetToken: *reset})
	if err != nil {
		return err
	}
	fp, err := relay.FingerprintFile(cfg.CertFile)
	if err != nil {
		return err
	}
	fmt.Printf("配置已写入: %s\n", path)
	fmt.Printf("监听地址:   %s\n", cfg.Listen)
	fmt.Printf("Relay 令牌: %s\n", cfg.Token)
	fmt.Printf("证书指纹:   %s\n", fp)
	fmt.Println()
	fmt.Println("启动 relay:")
	fmt.Printf("  fleet-relay run -config %s\n", path)
	fmt.Println()
	fmt.Println("agent 端（在每台内网主机上）:")
	fmt.Printf("  fleetd init -config <fleetd.json> -relay-addr <公网IP>:%s -relay-token %s -relay-fingerprint %s\n",
		portOf(cfg.Listen), cfg.Token, fp)
	fmt.Println("  # 然后重启 fleetd")
	fmt.Println()
	fmt.Println("客户端添加主机:")
	fmt.Printf("  fleet add --name <主机名> --addr <内网IP>:%s --token <agent-token> --user <SSH用户> \\\n", "7443")
	fmt.Printf("    --relay-addr <公网IP>:%s --relay-token %s --relay-fingerprint %s\n", portOf(cfg.Listen), cfg.Token, fp)
	return nil
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = relay.DefaultConfigPath()
	}
	cfg, err := relay.LoadConfig(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config %s not found; run `fleet-relay init` first", path)
		}
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	srv, err := relay.NewServer(cfg, logger)
	if err != nil {
		return err
	}
	ln, err := srv.Listen()
	if err != nil {
		return err
	}
	fp, _ := relay.FingerprintFile(cfg.CertFile)
	logger.Printf("fleet-relay %s listening on %s (fingerprint %s)", version.Version, ln.Addr(), fp)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return srv.Serve(ctx, ln)
}

func cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	config := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = relay.DefaultConfigPath()
	}
	cfg, err := relay.LoadConfig(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config %s not found; run `fleet-relay init` first", path)
		}
		return err
	}
	fp, err := relay.FingerprintFile(cfg.CertFile)
	if err != nil {
		return err
	}
	fmt.Printf("版本:     %s\n", version.Version)
	fmt.Printf("配置:     %s\n", path)
	fmt.Printf("监听:     %s\n", cfg.Listen)
	fmt.Printf("令牌:     %s\n", cfg.Token)
	fmt.Printf("指纹:     %s\n", fp)
	fmt.Println()
	fmt.Printf("agent:  fleetd init -config <fleetd.json> -relay-addr <公网IP>:%s -relay-token %s -relay-fingerprint %s\n",
		portOf(cfg.Listen), cfg.Token, fp)
	fmt.Printf("client: fleet add ... --relay-addr <公网IP>:%s --relay-token %s --relay-fingerprint %s\n",
		portOf(cfg.Listen), cfg.Token, fp)
	return nil
}

func portOf(listen string) string {
	i := -1
	for j := len(listen) - 1; j >= 0; j-- {
		if listen[j] == ':' {
			i = j
			break
		}
	}
	if i < 0 {
		return "7443"
	}
	return listen[i+1:]
}
