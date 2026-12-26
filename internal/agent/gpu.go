package agent

import "strings"

// cleanGPUName turns vendor-prefixed driver names into something compact that
// fits a TUI column, e.g. "NVIDIA GeForce RTX 4090" -> "RTX 4090".
func cleanGPUName(s string) string {
	s = strings.TrimSpace(s)
	for _, prefix := range []string{
		"NVIDIA GeForce ",
		"NVIDIA ",
		"AMD Radeon ",
		"AMD ",
		"Intel(R) ",
		"Intel ",
		"GeForce ",
	} {
		if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	return s
}
