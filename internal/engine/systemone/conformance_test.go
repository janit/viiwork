package systemone

import (
	"errors"
	"testing"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/engine/enginetest"
	"github.com/janit/viiwork/v2/internal/gpu"
)

// newTest is the engine with the host pinned: --help is the verified build's,
// and the page-cache guard never runs (no file, no size).
func newTest() *Engine {
	e := New()
	e.help = func(string) helpFacts { return pinnedBuild }
	e.modelSize = func(string) (int64, error) { return 0, errors.New("no file in tests") }
	return e
}

func TestConformance(t *testing.T) {
	enginetest.Run(t, newTest(),
		enginetest.Case{
			Name: "single card",
			Spec: engine.Spec{
				Name: "clef-flash", Path: "/models/clef-flash-Q8_0.gguf",
				GPUs: []int{0}, Port: 41899, Vendor: gpu.VendorNVIDIA,
				Context: 16384, Parallel: 4, Backends: 1,
			},
			Options: "binary: llama-server\nthreads: 4\n",
		},
		enginetest.Case{
			Name: "split pair",
			Spec: engine.Spec{
				Name: "clef-flash", Path: "/models/clef-flash-Q8_0.gguf",
				GPUs: []int{2, 3}, Port: 41898, Vendor: gpu.VendorNVIDIA,
				Context: 8192, Parallel: 2, Backends: 2,
			},
		},
	)
}

func TestDisplayName(t *testing.T) {
	if got := New().DisplayName(); got != "System One" {
		t.Errorf("DisplayName() = %q, want System One", got)
	}
}

func TestModelModality(t *testing.T) {
	if got := New().ModelModality(engine.Spec{}); got != "decision" {
		t.Errorf("ModelModality() = %q, want decision", got)
	}
	if got := engine.ModalityOf(New(), engine.Spec{}); got != "decision" {
		t.Errorf("engine.ModalityOf = %q, want decision", got)
	}
}
