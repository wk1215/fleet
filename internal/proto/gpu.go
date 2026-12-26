package proto

import (
	"strconv"
	"strings"
)

// GPU describes one GPU model present in a host. Identical cards (same model
// and VRAM) are aggregated into a single entry with Count > 1.
type GPU struct {
	Name   string `json:"name"`
	Memory uint64 `json:"memory,omitempty"` // bytes, 0 = unknown
	Count  int    `json:"count"`
}

// AggregateGPUs merges duplicate models while preserving discovery order.
func AggregateGPUs(in []GPU) []GPU {
	out := make([]GPU, 0, len(in))
	index := make(map[string]int, len(in))
	for _, g := range in {
		g.Name = strings.TrimSpace(g.Name)
		if g.Name == "" {
			continue
		}
		if g.Count < 1 {
			g.Count = 1
		}
		key := g.Name + "\x00" + strconv.FormatUint(g.Memory, 10)
		if i, ok := index[key]; ok {
			out[i].Count += g.Count
			continue
		}
		index[key] = len(out)
		out = append(out, g)
	}
	return out
}
