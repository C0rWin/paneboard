package main

import "strings"

// windows maps model-name prefixes to context sizes for transcripts that do not state one.
// The longest matching prefix wins.
var windows = []struct {
	prefix string
	size   int64
}{
	{"claude-", 200_000},
	{"gpt-4.1", 1_047_576},
	{"gpt-4o", 128_000},
	{"gpt-5", 400_000},
	{"o3", 200_000},
	{"o4", 200_000},
	{"gemini-", 1_048_576},
}

// contextWindow returns 0 for unknown models, so callers show tokens without a percentage.
func contextWindow(model string) int64 {
	m := strings.ToLower(model)
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	if strings.Contains(m, "[1m]") || strings.HasSuffix(m, "-1m") {
		return 1_000_000
	}
	var best int64
	n := 0
	for _, w := range windows {
		if strings.HasPrefix(m, w.prefix) && len(w.prefix) > n {
			best, n = w.size, len(w.prefix)
		}
	}
	return best
}
