package client

import (
	"fmt"
	"math"
	"strings"
	"time"

	"fleet/internal/proto"
)

// HumanBytes formats a byte count compactly.
func HumanBytes(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	v := float64(n)
	i := -1
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// HumanVRAM formats a VRAM size, rounding near-whole gigabytes: 8188 MiB ->
// "8 GB", 24564 MiB -> "24 GB".
func HumanVRAM(bytes uint64) string {
	if bytes == 0 {
		return ""
	}
	const gb = 1024 * 1024 * 1024
	if bytes >= gb {
		v := float64(bytes) / float64(gb)
		r := math.Round(v)
		if math.Abs(v-r) < 0.05 {
			return fmt.Sprintf("%.0f GB", r)
		}
		return fmt.Sprintf("%.1f GB", v)
	}
	return HumanBytes(bytes)
}

// SupportsDetails reports whether an agent advertises the extended host
// details (OS version and GPU/VRAM). Agents older than 0.2.0 do not send
// capabilities.
func SupportsDetails(info *proto.Info) bool {
	if info == nil {
		return false
	}
	for _, c := range info.Capabilities {
		if c == "gpu" || c == "os_detail" {
			return true
		}
	}
	// Transitional 0.1.0 builds already shipped OS/GPU fields before the
	// capabilities handshake existed.
	if len(info.GPUs) > 0 {
		return true
	}
	if info.OS == "windows" && info.Platform != "" && info.Platform != "windows" {
		return true
	}
	return false
}

// GPUModel formats one aggregated GPU entry, e.g. "2× RTX 4090 (24 GB)".
func GPUModel(g proto.GPU) string {
	count := g.Count
	if count < 1 {
		count = 1
	}
	name := g.Name
	if count > 1 {
		name = fmt.Sprintf("%d× %s", count, name)
	}
	if g.Memory > 0 {
		return name + " (" + HumanVRAM(g.Memory) + ")"
	}
	return name
}

// GPUModelWidth formats one GPU so that the VRAM suffix survives narrow
// columns: it shortens the model name first ("RTX 4060 Laptop GPU" -> "RTX 4060").
func GPUModelWidth(g proto.GPU, width int) string {
	if width <= 0 {
		return ""
	}
	count := g.Count
	if count < 1 {
		count = 1
	}
	prefix := ""
	if count > 1 {
		prefix = fmt.Sprintf("%d× ", count)
	}
	vram := ""
	if g.Memory > 0 {
		vram = " (" + HumanVRAM(g.Memory) + ")"
	}
	full := prefix + g.Name + vram
	if DisplayWidth(full) <= width {
		return full
	}
	for _, suffix := range []string{" Laptop GPU", " Laptop", " GPU", " Graphics"} {
		if strings.HasSuffix(g.Name, suffix) {
			candidate := prefix + strings.TrimSuffix(g.Name, suffix) + vram
			if DisplayWidth(candidate) <= width {
				return candidate
			}
		}
	}
	if vram != "" && width > DisplayWidth(prefix+vram)+4 {
		return prefix + truncateWidth(g.Name, width-DisplayWidth(prefix)-DisplayWidth(vram)) + vram
	}
	return truncateWidth(full, width)
}

// GPUSummary formats all GPUs on one line.
func GPUSummary(gpus []proto.GPU) string {
	if len(gpus) == 0 {
		return ""
	}
	parts := make([]string, 0, len(gpus))
	for _, g := range gpus {
		parts = append(parts, GPUModel(g))
	}
	return strings.Join(parts, " + ")
}

// GPUSummaryWidth is GPUSummary constrained to a display width.
func GPUSummaryWidth(gpus []proto.GPU, width int) string {
	if len(gpus) == 0 {
		return ""
	}
	if len(gpus) == 1 {
		return GPUModelWidth(gpus[0], width)
	}
	parts := make([]string, 0, len(gpus))
	for _, g := range gpus {
		parts = append(parts, GPUModel(g))
	}
	return truncateWidth(strings.Join(parts, " + "), width)
}

// GPUCount returns the total number of physical GPUs.
func GPUCount(gpus []proto.GPU) int {
	n := 0
	for _, g := range gpus {
		c := g.Count
		if c < 1 {
			c = 1
		}
		n += c
	}
	return n
}

// GPUTotalVRAM sums VRAM across all cards (bytes).
func GPUTotalVRAM(gpus []proto.GPU) uint64 {
	var total uint64
	for _, g := range gpus {
		c := g.Count
		if c < 1 {
			c = 1
		}
		total += g.Memory * uint64(c)
	}
	return total
}

// ShortOS compacts a platform string for the table, while the detail view
// keeps the full version: "Windows 11 Pro 23H2 (22631.4890)" -> "Win11 Pro 23H2",
// "Ubuntu 24.04.5 LTS" -> "Ubuntu 24.04.5", "Debian GNU/Linux 12 (bookworm)" -> "Debian 12".
func ShortOS(platform, osName string) string {
	s := strings.TrimSpace(platform)
	if s == "" {
		s = osName
	}
	s = strings.ReplaceAll(s, " LTS", "")
	if strings.HasPrefix(s, "Windows Server ") {
		rest := strings.TrimPrefix(s, "Windows Server ")
		if f := strings.Fields(rest); len(f) > 0 {
			return "WinServer " + f[0]
		}
	}
	if strings.HasPrefix(s, "Windows ") {
		s = "Win" + strings.TrimPrefix(s, "Windows ")
	}
	if i := strings.Index(s, " ("); i > 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, "Debian GNU/Linux ") {
		s = "Debian " + strings.TrimPrefix(s, "Debian GNU/Linux ")
	}
	return s
}

// HumanUptime formats seconds as d/h/m.
func HumanUptime(sec int64) string {
	if sec <= 0 {
		return "-"
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh%dm", h, m)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

// Latency formats a round-trip time.
func Latency(d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	if ms < 10 {
		return fmt.Sprintf("%.1fms", ms)
	}
	return fmt.Sprintf("%.0fms", ms)
}

// MemPct returns memory usage percentage.
func MemPct(used, total uint64) string {
	if total == 0 {
		return "-"
	}
	p := float64(used) / float64(total) * 100
	return fmt.Sprintf("%.0f%%", math.Round(p))
}

// LoadString formats the 1-minute load average relative to cores.
func LoadString(load float64, cores int) string {
	if cores <= 0 {
		cores = 1
	}
	return fmt.Sprintf("%.2f", load)
}

// Trim truncates a string to at most n runes.
func Trim(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// PadRight pads with spaces to n display cells.
func PadRight(s string, n int) string {
	w := DisplayWidth(s)
	if w >= n {
		return s
	}
	return s + strings.Repeat(" ", n-w)
}

// PadLeft pads with spaces to n display cells.
func PadLeft(s string, n int) string {
	w := DisplayWidth(s)
	if w >= n {
		return s
	}
	return strings.Repeat(" ", n-w) + s
}

// DisplayWidth approximates terminal cell width, treating CJK and emoji as
// double width and combining marks as zero width.
func DisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += RuneWidth(r)
	}
	return w
}

// RuneWidth returns the terminal cell width of one rune.
func RuneWidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case r < 32 || (r >= 0x7f && r < 0xa0):
		return 0
	case r >= 0x0300 && r <= 0x036f: // combining marks
		return 0
	case r >= 0x200b && r <= 0x200f: // zero width / bidi marks
		return 0
	case r >= 0xfe00 && r <= 0xfe0f: // variation selectors
		return 0
	case r >= 0x1f000 && r <= 0x1faff: // emoji
		return 2
	case r >= 0x1100 && r <= 0x115f, // hangul jamo
		r >= 0x2e80 && r <= 0x303e,
		r >= 0x3041 && r <= 0x33ff,
		r >= 0x3400 && r <= 0x4dbf,
		r >= 0x4e00 && r <= 0x9fff,
		r >= 0xa000 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}
