//go:build linux

package agent

import (
	"os"
	"strconv"
	"strings"
	"syscall"

	"fleet/internal/proto"
)

func fillPlatform(in *proto.Info, root string) {
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if sec, err := strconv.ParseFloat(f[0], 64); err == nil {
				in.UptimeSec = int64(sec)
			}
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 3 {
			in.Load1, _ = strconv.ParseFloat(f[0], 64)
			in.Load5, _ = strconv.ParseFloat(f[1], 64)
			in.Load15, _ = strconv.ParseFloat(f[2], 64)
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		vals := make(map[string]uint64, 16)
		for _, line := range strings.Split(string(b), "\n") {
			parts := strings.Fields(line)
			if len(parts) < 2 {
				continue
			}
			v, err := strconv.ParseUint(parts[1], 10, 64)
			if err != nil {
				continue
			}
			vals[strings.TrimSuffix(parts[0], ":")] = v * 1024
		}
		in.MemTotal = vals["MemTotal"]
		avail := vals["MemAvailable"]
		if avail == 0 {
			avail = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
		}
		if avail < in.MemTotal {
			in.MemUsed = in.MemTotal - avail
		}
		in.SwapTotal = vals["SwapTotal"]
		if vals["SwapTotal"] > vals["SwapFree"] {
			in.SwapUsed = vals["SwapTotal"] - vals["SwapFree"]
		}
	}
	var st syscall.Statfs_t
	p := root
	if p == "" {
		p = "/"
	}
	if err := syscall.Statfs(p, &st); err == nil {
		in.DiskTotal = st.Blocks * uint64(st.Bsize)
		in.DiskFree = st.Bavail * uint64(st.Bsize)
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		in.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				in.Platform = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
			}
		}
	}
}
