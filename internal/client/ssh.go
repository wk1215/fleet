package client

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// SSHBin locates the system ssh client.
func SSHBin() (string, error) {
	if p, err := exec.LookPath("ssh"); err == nil {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		candidates := []string{
			`C:\Windows\System32\OpenSSH\ssh.exe`,
			`C:\Program Files\Git\usr\bin\ssh.exe`,
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c, nil
			}
		}
		return "", errors.New("ssh.exe not found; enable the Windows OpenSSH Client optional feature")
	}
	return "", errors.New("ssh not found in PATH")
}

// SSHArgs builds the argument vector for an interactive (or command) login.
func SSHArgs(cfg *Config, h *Host, cmd []string) ([]string, error) {
	bin, err := SSHBin()
	if err != nil {
		return nil, err
	}
	if _, err := cfg.WriteSSHConfig(); err != nil {
		return nil, fmt.Errorf("write ssh config: %w", err)
	}
	// Make sure the known_hosts parent exists.
	if err := os.MkdirAll(cfg.Dir(), 0o700); err != nil {
		return nil, err
	}
	args := []string{bin, "-F", cfg.SSHConfigPath(), h.Alias()}
	if len(cmd) > 0 {
		args = append(args, "--")
		args = append(args, cmd...)
	}
	return args, nil
}

// RunSSH runs ssh and waits for it to finish. Used by the TUI, which must
// regain control afterwards.
func RunSSH(cfg *Config, h *Host, cmd []string) error {
	argv, err := SSHArgs(cfg, h, cmd)
	if err != nil {
		return err
	}
	c := exec.Command(argv[0], argv[1:]...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("ssh exited with status %d", ee.ExitCode())
		}
		return err
	}
	return nil
}

// DescribeSSH returns the human-readable ssh command for a host.
func DescribeSSH(cfg *Config, h *Host) string {
	parts := []string{"ssh", "-F", cfg.SSHConfigPath(), h.Alias()}
	return strings.Join(parts, " ")
}
