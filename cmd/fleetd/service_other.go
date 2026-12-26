//go:build !windows

package main

import (
	"context"
	"errors"
)

func isWindowsService() bool { return false }

func runAsWindowsService(name string, run func(context.Context) error) error {
	return errors.New("-service is only supported on Windows")
}
