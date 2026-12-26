//go:build windows

package agent

import (
	"strings"

	"golang.org/x/sys/windows/registry"

	"fleet/internal/proto"
)

const displayClassKey = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

// collectGPUs reads the display driver registry keys. DriverDesc gives the
// model and HardwareInformation.qwMemorySize gives VRAM in bytes (the WMI
// AdapterRAM field is capped at 4 GB and unusable for modern cards).
func collectGPUs() []proto.GPU {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClassKey,
		registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return nil
	}
	defer k.Close()
	subs, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var gpus []proto.GPU
	for _, sub := range subs {
		if len(sub) != 4 || !allDigits(sub) {
			continue
		}
		sk, err := registry.OpenKey(k, sub, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		desc, _, _ := sk.GetStringValue("DriverDesc")
		var mem uint64
		if v, _, err := sk.GetIntegerValue("HardwareInformation.qwMemorySize"); err == nil {
			mem = v
		}
		if mem == 0 {
			if v, _, err := sk.GetIntegerValue("HardwareInformation.MemorySize"); err == nil {
				mem = uint64(uint32(v))
			}
		}
		sk.Close()
		if desc == "" || isVirtualAdapter(desc) {
			continue
		}
		gpus = append(gpus, proto.GPU{Name: cleanGPUName(desc), Memory: mem, Count: 1})
	}
	return proto.AggregateGPUs(gpus)
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isVirtualAdapter(desc string) bool {
	l := strings.ToLower(desc)
	for _, bad := range []string{
		"microsoft basic display",
		"microsoft remote display",
		"remote display adapter",
		"microsoft hyper-v",
	} {
		if strings.Contains(l, bad) {
			return true
		}
	}
	return false
}
