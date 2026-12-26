//go:build linux

package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fleet/internal/proto"
)

func collectGPUs() []proto.GPU {
	gpus := collectNvidiaSMI()
	if len(gpus) == 0 {
		gpus = append(gpus, collectNvidiaProc()...)
	}
	gpus = append(gpus, collectSysfsGPUs()...)
	return proto.AggregateGPUs(gpus)
}

// parseNvidiaSMI parses `nvidia-smi --query-gpu=name,memory.total
// --format=csv,noheader,nounits` output. Memory is reported in MiB.
func parseNvidiaSMI(out string) []proto.GPU {
	var gpus []proto.GPU
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(strings.ToLower(line), "no devices") {
			continue
		}
		parts := strings.SplitN(line, ",", 2)
		name := cleanGPUName(parts[0])
		if name == "" {
			continue
		}
		g := proto.GPU{Name: name, Count: 1}
		if len(parts) == 2 {
			mib, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
			if err == nil && mib > 0 {
				g.Memory = uint64(mib * 1024 * 1024)
			}
		}
		gpus = append(gpus, g)
	}
	return gpus
}

func collectNvidiaSMI() []proto.GPU {
	path := ""
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		path = p
	}
	if path == "" {
		for _, p := range []string{
			"/usr/bin/nvidia-smi",
			"/usr/local/bin/nvidia-smi",
			"/usr/local/nvidia/bin/nvidia-smi",
			"/opt/bin/nvidia-smi",
		} {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				path = p
				break
			}
		}
	}
	if path == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, path,
		"--query-gpu=name,memory.total",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}
	return parseNvidiaSMI(string(out))
}

// collectNvidiaProc is a fallback for systems without nvidia-smi in PATH.
func collectNvidiaProc() []proto.GPU {
	files, _ := filepath.Glob("/proc/driver/nvidia/gpus/*/information")
	var gpus []proto.GPU
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(line, "Model:") {
				continue
			}
			name := cleanGPUName(strings.TrimPrefix(line, "Model:"))
			if name != "" {
				gpus = append(gpus, proto.GPU{Name: name, Count: 1})
			}
			break
		}
	}
	return gpus
}

// collectSysfsGPUs finds AMD (amdgpu) and Intel (i915/xe) VRAM sizes exposed
// by the kernel driver.
func collectSysfsGPUs() []proto.GPU {
	seen := make(map[string]bool)
	var gpus []proto.GPU
	for _, pattern := range []string{
		"/sys/class/drm/card[0-9]*/device/mem_info_vram_total",
		"/sys/class/drm/card[0-9]*/device/lmem_total_bytes",
	} {
		paths, _ := filepath.Glob(pattern)
		for _, p := range paths {
			dev := filepath.Dir(p)
			if seen[dev] {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			vram, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
			if err != nil || vram == 0 {
				continue
			}
			seen[dev] = true
			gpus = append(gpus, proto.GPU{Name: pciGPUName(dev), Memory: vram, Count: 1})
		}
	}
	return gpus
}

// pciGPUName resolves a readable model name for a PCI device via lspci.
func pciGPUName(devDir string) string {
	uevent, err := os.ReadFile(filepath.Join(devDir, "uevent"))
	if err != nil {
		return "GPU"
	}
	slot := ""
	for _, line := range strings.Split(string(uevent), "\n") {
		if strings.HasPrefix(line, "PCI_SLOT_NAME=") {
			slot = strings.TrimSpace(strings.TrimPrefix(line, "PCI_SLOT_NAME="))
			break
		}
	}
	if slot == "" {
		return "GPU"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lspci", "-mm", "-s", slot).Output()
	if err != nil {
		return "GPU"
	}
	// 01:00.0 "VGA compatible controller" "NVIDIA Corporation" "AD107M [...]"
	parts := strings.Split(string(out), `"`)
	if len(parts) >= 4 {
		name := strings.TrimSpace(parts[3])
		if i, j := strings.Index(name, "["), strings.LastIndex(name, "]"); i >= 0 && j > i {
			name = strings.TrimSpace(name[i+1 : j])
		}
		if name = cleanGPUName(name); name != "" {
			return name
		}
	}
	return "GPU"
}
