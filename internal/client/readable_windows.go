//go:build windows

package client

import (
	"time"

	"golang.org/x/sys/windows"
)

// waitReadable reports whether the console input handle has events pending.
func waitReadable(fd int, d time.Duration) bool {
	ev, err := windows.WaitForSingleObject(windows.Handle(fd), uint32(d/time.Millisecond))
	if err != nil {
		return false
	}
	return ev == windows.WAIT_OBJECT_0
}
