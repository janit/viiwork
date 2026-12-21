// Package basalt is the Basalt engine (github.com/jesdga95/basalt): a C++/CUDA
// inference engine for NVIDIA Blackwell (sm_120, sm_121) with the experts of
// a mixture-of-experts model that do not fit in VRAM in system RAM, behind a
// Python server, `basalt serve`, that speaks the OpenAI and Anthropic APIs.
//
// models[].path is a `.basalt` pack: one file carrying the weights, the
// tokenizer, the chat template, the drafter and the vision projector. Packs
// are published per model (Hugging Face, jesdga/*-Basalt); a GGUF is not one.
//
// Pinning belongs to the node. Basalt numbers cards within
// CUDA_VISIBLE_DEVICES, which the node narrows to the backend's cards, so
// Command passes --gpu 0..n-1; two or more cards also need --gpu-mode, which
// is this engine's gpu_mode key.
package basalt

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
)

const name = "basalt"

func init() { engine.Register(New()) }

var (
	_ engine.Engine             = (*Engine)(nil)
	_ engine.OptionsValidator   = (*Engine)(nil)
	_ engine.DisplayNamer       = (*Engine)(nil)
	_ engine.ImageReader        = (*Engine)(nil)
	_ engine.ReasoningSeparator = (*Engine)(nil)
)

// Engine runs `basalt serve`. It holds no per-backend state.
type Engine struct {
	client *http.Client
}

func New() *Engine {
	return &Engine{client: &http.Client{Transport: &http.Transport{
		MaxIdleConns:    100,
		IdleConnTimeout: 30 * time.Second,
	}}}
}

func (e *Engine) Name() string { return name }

func (e *Engine) DisplayName() string { return "Basalt" }

// SeparatesReasoning: the server streams reasoning as delta.reasoning_content
// and the answer as delta.content.
func (e *Engine) SeparatesReasoning() bool { return true }

// DefaultStartupTimeout is 30 minutes: a pack of 80-120 GB read into RAM and
// VRAM from a slow disk is minutes, and Basalt reports its progress meanwhile.
func (e *Engine) DefaultStartupTimeout() time.Duration { return 30 * time.Minute }

// Command builds the `basalt serve` command line. --max-context is per slot
// (every slot reaches it, from one KV pool), and --max-running is the slot
// count. Operator flags in models[].args come last and win.
func (e *Engine) Command(s engine.Spec) (engine.Command, error) {
	opts, err := options(s)
	if err != nil {
		return engine.Command{}, err
	}
	if len(s.GPUs) == 0 {
		return engine.Command{}, errNoGPUs
	}
	args := []string{
		"serve", s.Path,
		"--alias", s.Name,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(s.Port),
		"--max-context", strconv.Itoa(s.Context),
		"--max-running", strconv.Itoa(max(s.Parallel, 1)),
		"--gpu", gpuList(len(s.GPUs)),
	}
	if len(s.GPUs) > 1 {
		args = append(args, "--gpu-mode", opts.GPUMode)
	}
	if opts.KV != "" {
		args = append(args, "--kv", opts.KV)
	}
	// HOME is where the server keeps its own state (the container image sets
	// /data); the node's is fine. Nothing here keys the API: --api-key is a
	// command-line flag only, so an inherited variable cannot turn the node's
	// probes into 401s.
	return engine.Command{Path: opts.Binary, Args: append(args, s.Args...)}, nil
}

func gpuList(n int) string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	return strings.Join(ids, ",")
}
