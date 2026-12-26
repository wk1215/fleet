//go:build !linux && !windows

package agent

import "fleet/internal/proto"

// fillPlatform leaves platform metrics empty on less common agent platforms.
func fillPlatform(in *proto.Info, root string) {}
