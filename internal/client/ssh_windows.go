//go:build windows

package client

// ExecSSH runs ssh and waits; Windows has no execve.
func ExecSSH(cfg *Config, h *Host, cmd []string) error {
	return RunSSH(cfg, h, cmd)
}
