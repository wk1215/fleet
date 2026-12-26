//go:build !windows

package client

import (
	"os"
	"syscall"
)

// ignoredSignals are swallowed by the TUI while a child ssh owns the terminal.
func ignoredSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGQUIT, syscall.SIGTSTP}
}
