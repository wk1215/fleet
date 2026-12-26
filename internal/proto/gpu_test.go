package proto

import "testing"

func TestAggregateGPUs(t *testing.T) {
	in := []GPU{
		{Name: "RTX 4090", Memory: 24 << 30},
		{Name: "RTX 4090", Memory: 24 << 30},
		{Name: "A100-SXM4-80GB", Memory: 80 << 30},
		{Name: "RTX 4090", Memory: 24 << 30},
		{Name: "  ", Memory: 1},
		{Name: "RTX 4090", Memory: 12 << 30}, // different memory stays separate
	}
	out := AggregateGPUs(in)
	if len(out) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(out), out)
	}
	if out[0].Name != "RTX 4090" || out[0].Count != 3 || out[0].Memory != 24<<30 {
		t.Errorf("unexpected first entry: %+v", out[0])
	}
	if out[1].Name != "A100-SXM4-80GB" || out[1].Count != 1 {
		t.Errorf("unexpected second entry: %+v", out[1])
	}
	if out[2].Count != 1 || out[2].Memory != 12<<30 {
		t.Errorf("unexpected third entry: %+v", out[2])
	}
	if got := AggregateGPUs(nil); len(got) != 0 {
		t.Errorf("AggregateGPUs(nil) = %+v", got)
	}
}
