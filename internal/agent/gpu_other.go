//go:build !linux && !windows

package agent

import "fleet/internal/proto"

func collectGPUs() []proto.GPU { return nil }
