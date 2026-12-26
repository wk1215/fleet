//go:build linux

package agent

import (
	"testing"

	"fleet/internal/proto"
)

func TestParseNvidiaSMI(t *testing.T) {
	out := `NVIDIA GeForce RTX 4090, 24564
NVIDIA GeForce RTX 4090, 24564
NVIDIA A100-SXM4-80GB, 81920
`
	gpus := proto.AggregateGPUs(parseNvidiaSMI(out))
	if len(gpus) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(gpus), gpus)
	}
	if gpus[0].Name != "RTX 4090" || gpus[0].Count != 2 {
		t.Errorf("unexpected first entry: %+v", gpus[0])
	}
	want := uint64(24564) * 1024 * 1024
	if gpus[0].Memory != want {
		t.Errorf("memory = %d, want %d", gpus[0].Memory, want)
	}
	if gpus[1].Name != "A100-SXM4-80GB" || gpus[1].Count != 1 || gpus[1].Memory != 81920*1024*1024 {
		t.Errorf("unexpected second entry: %+v", gpus[1])
	}

	if g := parseNvidiaSMI("No devices were found\n"); len(g) != 0 {
		t.Errorf("expected no devices, got %+v", g)
	}
	if g := parseNvidiaSMI(""); len(g) != 0 {
		t.Errorf("expected empty, got %+v", g)
	}
	// Missing memory column still yields the model name.
	g := parseNvidiaSMI("NVIDIA GeForce RTX 3060")
	if len(g) != 1 || g[0].Name != "RTX 3060" || g[0].Memory != 0 {
		t.Errorf("unexpected parse: %+v", g)
	}
}
