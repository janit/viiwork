package systemone

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// needsNoMmap reports whether a model is at least 80% of host RAM, the point
// at which mmap-loading it thrashes the page cache. The llamacpp engine's
// rule, kept here as well: engines stand alone (C7).
func needsNoMmap(modelBytes, totalRAMBytes int64) bool {
	if totalRAMBytes <= 0 || modelBytes <= 0 {
		return false
	}
	// modelBytes >= 0.8 * RAM, in integers so exactly 80% is not lost to
	// float rounding.
	return modelBytes*5 >= totalRAMBytes*4
}

// multiPartGGUFRe matches the llama.cpp multi-part naming convention,
// <prefix>-NNNNN-of-MMMMM.gguf. Decision checkpoints are single files in
// practice, but a multi-part one loads under the same page-cache arithmetic.
var multiPartGGUFRe = regexp.MustCompile(`^(.+)-(\d{5})-of-(\d{5})\.gguf$`)

// modelTotalSize is the on-disk size of a model: one file, or the sum of
// every part of a multi-part GGUF.
func modelTotalSize(path string) (int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	m := multiPartGGUFRe.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return st.Size(), nil
	}
	pattern := filepath.Join(filepath.Dir(path), fmt.Sprintf("%s-?????-of-%s.gguf", m[1], m[3]))
	parts, err := filepath.Glob(pattern)
	if err != nil || len(parts) == 0 {
		return st.Size(), nil
	}
	var total int64
	for _, p := range parts {
		if ps, err := os.Stat(p); err == nil {
			total += ps.Size()
		}
	}
	if total == 0 {
		return st.Size(), nil
	}
	return total, nil
}
