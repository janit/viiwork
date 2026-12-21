package basalt

import (
	"errors"
	"fmt"
	"slices"

	"github.com/janit/viiwork/v2/internal/engine"
)

var errNoGPUs = errors.New("basalt: a backend needs a GPU (Basalt runs on NVIDIA Blackwell only)")

// Options is a model's `basalt:` block. The engine's long tail (expert cache,
// prefill, drafting, vision) goes in models[].args.
type Options struct {
	// Binary is the `basalt` launcher of a built tree; it finds its Python
	// server and .venv beside it.
	Binary string `yaml:"binary"`
	// GPUMode is --gpu-mode for a backend of two or more cards: peer, split
	// or pool. Basalt requires it then and refuses it for one card, so it is
	// only generated for several.
	GPUMode string `yaml:"gpu_mode"`
	// KV is --kv, the cache's precision (fp16, int8, nvfp4, ... per model).
	// Empty leaves Basalt's default; int8 is what its docs recommend.
	KV string `yaml:"kv"`
}

func defaultOptions() Options {
	return Options{Binary: "/opt/basalt/bin/basalt", GPUMode: "peer", KV: "int8"}
}

func options(s engine.Spec) (Options, error) {
	o := defaultOptions()
	err := engine.DecodeOptions(s, &o)
	return o, err
}

// ValidateOptions checks the basalt block.
func (e *Engine) ValidateOptions(path string, s engine.Spec) error {
	o, err := options(s)
	if err != nil {
		return fmt.Errorf("%s.basalt: %w", path, err)
	}
	if o.Binary == "" {
		return fmt.Errorf("%s.basalt.binary must not be empty", path)
	}
	if !slices.Contains([]string{"peer", "split", "pool"}, o.GPUMode) {
		return fmt.Errorf("%s.basalt.gpu_mode %q must be one of: peer, split, pool", path, o.GPUMode)
	}
	if len(s.GPUs) == 0 {
		return fmt.Errorf("%s.gpus: basalt runs on NVIDIA Blackwell cards only, and this model has none", path)
	}
	return nil
}
