package systemone

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/gguf"
)

// Options is the systemone: block of a models[] entry. Kept deliberately
// small: llama-server resolves the long tail itself, and the right home for
// any flag this list does not have is models[].args.
type Options struct {
	// Binary is the llama-server that serves decision models. A fleet that
	// runs chat on one llama.cpp build and decision models on a newer one
	// names the newer build here.
	Binary string `yaml:"binary"`
	// Threads is the per-backend --threads; 0 divides the CPUs across the
	// model's backends, as the llamacpp engine does.
	Threads int `yaml:"threads"`
	// Mmproj is the model's multimodal projector, a GGUF file. With it the
	// backend answers questions about images (and audio, where the model
	// supports it); without it it says no, and the router sends image
	// questions elsewhere.
	Mmproj string `yaml:"mmproj"`
}

// defaults are what an operator gets when they write no block at all.
func defaults() Options {
	return Options{Binary: "llama-server"}
}

// options decodes a spec's block over the defaults.
func options(s engine.Spec) (Options, error) {
	o := defaults()
	if err := engine.DecodeOptions(s, &o); err != nil {
		return Options{}, err
	}
	return o, nil
}

// ValidateOptions enforces the rules about the block. A rule that needs the
// mmproj file tolerates its absence: validation also runs in the setup
// wizard, which checks container paths from the host (the llamacpp engine's
// mmproj rule is the precedent).
func (e *Engine) ValidateOptions(path string, s engine.Spec) error {
	o, err := options(s)
	if err != nil {
		return fmt.Errorf("%s.%s: %w", path, Name, err)
	}
	if o.Threads < 0 {
		return fmt.Errorf("%s.systemone.threads must be >= 0 (0 = auto)", path)
	}
	if o.Mmproj != "" {
		if err := validateMmproj(path, o); err != nil {
			return err
		}
	}
	return nil
}

// projectorArch is the GGUF architecture of a vision projector.
const projectorArch = "clip"

func validateMmproj(path string, o Options) error {
	if o.Mmproj == "" {
		return nil
	}
	if !filepath.IsAbs(o.Mmproj) {
		return fmt.Errorf("%s.systemone.mmproj must be an absolute path to the model's projector (got %q)", path, o.Mmproj)
	}
	info, err := gguf.Read(o.Mmproj)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return fmt.Errorf("%s.systemone.mmproj: %w", path, err)
	case info.Arch != projectorArch:
		return fmt.Errorf("%s.systemone.mmproj %s is not a projector: its architecture is %q, a projector's is %q", path, o.Mmproj, info.Arch, projectorArch)
	}
	return nil
}
