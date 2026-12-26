package agent

import "testing"

func TestCleanGPUName(t *testing.T) {
	cases := map[string]string{
		"NVIDIA GeForce RTX 4090":         "RTX 4090",
		"NVIDIA A100-SXM4-80GB":           "A100-SXM4-80GB",
		"NVIDIA H100 80GB HBM3":           "H100 80GB HBM3",
		"AMD Radeon RX 7900 XTX":          "RX 7900 XTX",
		"AMD Instinct MI300X":             "Instinct MI300X",
		"Intel(R) Arc(TM) A770 Graphics":  "Arc(TM) A770 Graphics",
		"GeForce RTX 4060 Max-Q / Mobile": "RTX 4060 Max-Q / Mobile",
		"Tesla T4":                        "Tesla T4",
		"  NVIDIA GeForce RTX 3090  ":     "RTX 3090",
		"nvidia geforce rtx 4080":         "rtx 4080",
	}
	for in, want := range cases {
		if got := cleanGPUName(in); got != want {
			t.Errorf("cleanGPUName(%q) = %q, want %q", in, got, want)
		}
	}
}
