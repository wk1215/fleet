//go:build windows

package client

import "os"

func ignoredSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
