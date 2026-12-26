//go:build !windows

package client

import (
	"os"
	"syscall"
)

// ExecSSH replaces the current process with ssh (zero overhead).
func ExecSSH(cfg *Config, h *Host, cmd []string) error {
	argv, err := SSHArgs(cfg, h, cmd)
	if err != nil {
		return err
	}
	return syscall.Exec(argv[0], argv, os.Environ())
}
