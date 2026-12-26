package agent

import (
	"net"
	"os"
	"runtime"
	"time"

	"fleet/internal/proto"
	"fleet/internal/version"
)

// collectInfo builds a host snapshot. Platform specific fields are filled by
// fillPlatform (info_linux.go / info_windows.go / info_other.go).
func (s *Server) collectInfo() proto.Info {
	now := time.Now()
	host, _ := os.Hostname()
	info := proto.Info{
		Name:         s.cfg.Name,
		Hostname:     host,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		CPUCores:     runtime.NumCPU(),
		AgentVersion: version.Version,
		Capabilities: []string{"os_detail", "gpu"},
		AgentStarted: s.started,
		SSHPort:      s.cfg.SSHPort,
		Tags:         s.cfg.Tags,
		ServerTime:   now,
		GPUs:         s.gpuSnapshot(),
	}
	fillPlatform(&info, s.root)
	if info.IPs == nil {
		info.IPs = localIPs()
	}
	if !info.BootTime.IsZero() && info.UptimeSec == 0 {
		info.UptimeSec = int64(now.Sub(info.BootTime).Seconds())
	}
	if info.UptimeSec > 0 && info.BootTime.IsZero() {
		info.BootTime = now.Add(-time.Duration(info.UptimeSec) * time.Second)
	}
	return info
}

// localIPs lists non-loopback, non-link-local interface addresses, IPv4 first.
func localIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var v4, v6 []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip := ipNet.IP
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			if v := ip.To4(); v != nil {
				v4 = append(v4, v.String())
			} else {
				v6 = append(v6, ip.String())
			}
		}
	}
	out := append(v4, v6...)
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}
