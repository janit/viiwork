package colibri

import (
	"fmt"

	"github.com/janit/viiwork/v2/internal/engine"
)

// Options is a model's `colibri:` block. Everything else colibri can be told
// goes in models[].args (gateway flags such as --max-queue) or models[].env
// (the engine's own variables, such as USAGE_SAVE or Q38_KV).
type Options struct {
	// Binary is the `coli` launcher. The engine binaries are found next to
	// it, so it is the path inside the checkout, not a symlink elsewhere.
	Binary string `yaml:"binary"`
	// VRAM is colibri's --vram: the GPU budget in GB across the backend's
	// cards. Zero lets colibri size it from the free memory it finds.
	VRAM float64 `yaml:"vram"`
}

func defaultOptions() Options { return Options{Binary: "/opt/colibri/c/coli"} }

// ValidateOptions checks the colibri block.
func (e *Engine) ValidateOptions(path string, s engine.Spec) error {
	opts := defaultOptions()
	if err := engine.DecodeOptions(s, &opts); err != nil {
		return fmt.Errorf("%s.colibri: %w", path, err)
	}
	if opts.Binary == "" {
		return fmt.Errorf("%s.colibri.binary must not be empty", path)
	}
	if opts.VRAM < 0 {
		return fmt.Errorf("%s.colibri.vram %v must not be negative", path, opts.VRAM)
	}
	if opts.VRAM > 0 && len(s.GPUs) == 0 {
		return fmt.Errorf("%s.colibri.vram is a GPU budget, and this model has no gpus", path)
	}
	return nil
}
