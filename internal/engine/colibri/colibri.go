// Package colibri is the colibri engine (github.com/JustVugg/colibri): a C
// inference engine for mixture-of-experts models that keeps the hot experts on
// the card, the warm ones in RAM and the cold ones on the disk, behind a Python
// gateway, `coli serve`, that speaks the OpenAI API.
//
// models[].path is a colibri model directory: what `coli import` writes from
// a published GGUF (config.json, the tokenizer, the chat template and a
// gguf.json naming the file), or a checkpoint colibri reads natively. The
// engine family is chosen by colibri from that directory's config.json; the
// image must carry that family's engine binary (docker/Dockerfile.colibri*,
// COLIBRI_TARGETS).
//
// Pinning belongs to the node. It narrows the cards the child sees
// (CUDA_VISIBLE_DEVICES, or ROCR_VISIBLE_DEVICES on Radeon, which the HIP
// build honours), and Command passes --gpu 0..n-1, the indexes inside that
// set, because colibri's --gpu otherwise defaults to whatever its own probe of
// the machine recommends. A backend with no cards gets --gpu none.
package colibri

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/hostinfo"
)

const name = "colibri"

func init() { engine.Register(New()) }

var (
	_ engine.Engine             = (*Engine)(nil)
	_ engine.OptionsValidator   = (*Engine)(nil)
	_ engine.CPURunner          = (*Engine)(nil)
	_ engine.DisplayNamer       = (*Engine)(nil)
	_ engine.ImageReader        = (*Engine)(nil)
	_ engine.ReasoningSeparator = (*Engine)(nil)
)

// Engine runs `coli serve`. It holds no per-backend state.
type Engine struct {
	client *http.Client
	nproc  func() int
}

func New() *Engine {
	return &Engine{
		client: &http.Client{Transport: &http.Transport{
			MaxIdleConns:    100,
			IdleConnTimeout: 30 * time.Second,
		}},
		nproc: hostinfo.PhysicalCPUs,
	}
}

func (e *Engine) Name() string { return name }

// DisplayName is the project's own spelling, without the accent its logo
// carries.
func (e *Engine) DisplayName() string { return "colibri" }

// RunsOnCPU: colibri's default build is CPU only, and every family runs there.
func (e *Engine) RunsOnCPU() bool { return true }

// SeparatesReasoning: the gateway streams a thinking model's reasoning as
// delta.reasoning_content, without <think> tags, and the answer as
// delta.content (openai_server.py's stream events).
func (e *Engine) SeparatesReasoning() bool { return true }

// DefaultStartupTimeout is 30 minutes. The gateway answers nothing until the
// engine has loaded, which for a large MoE read from a slow disk is minutes;
// colibri streams the experts it does not hold, so load time is the dense part
// and the card's expert tier, not the whole checkpoint.
func (e *Engine) DefaultStartupTimeout() time.Duration { return 30 * time.Minute }

// Command builds the `coli serve` command line.
//
// The node's numbers all reach the engine: --model-id is the mesh name,
// --kv-slots the slot count, and --ctx the context of each slot (colibri sizes
// its context bank per KV slot). Neither --max-tokens nor the admission queue
// is set: a request's budget is the client's, and the node never sends a
// backend more requests than it has slots, so colibri's own queue (default 8)
// only absorbs a burst the node's count has not caught up with. An operator
// flag in models[].args wins, since the gateway's argparse takes the last
// occurrence.
func (e *Engine) Command(s engine.Spec) (engine.Command, error) {
	opts := defaultOptions()
	if err := engine.DecodeOptions(s, &opts); err != nil {
		return engine.Command{}, err
	}
	args := []string{
		"serve",
		"--model", s.Path,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(s.Port),
		"--model-id", s.Name,
		"--kv-slots", strconv.Itoa(max(s.Parallel, 1)),
		"--ctx", strconv.Itoa(s.Context),
		"--gpu", gpuList(len(s.GPUs)),
	}
	if opts.VRAM > 0 && len(s.GPUs) > 0 {
		args = append(args, "--vram", strconv.FormatFloat(opts.VRAM, 'f', -1, 64))
	}

	// COLI_API_KEY keys every route, /health's details included: one inherited
	// from the node's environment would turn the node's probes and forwards
	// into 401s, and the backend binds loopback only.
	env := []string{"COLI_API_KEY="}
	if s.Backends > 1 {
		// colibri sizes its OpenMP team from the physical cores, each backend
		// all of them; several backends on one host then oversubscribe a
		// memory-bound decode. A fair share, as llama.cpp's --threads gets.
		// models[].env comes after this, so an operator's value wins.
		env = append(env, "OMP_NUM_THREADS="+strconv.Itoa(fairShare(e.nproc(), s.Backends)))
	}
	return engine.Command{Path: opts.Binary, Args: append(args, s.Args...), Env: env}, nil
}

// gpuList is --gpu for a backend of n cards: the indexes inside the set the
// node made visible, or "none" for a CPU backend.
func gpuList(n int) string {
	if n == 0 {
		return "none"
	}
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	return strings.Join(ids, ",")
}

func fairShare(nproc, backends int) int {
	if backends < 1 {
		backends = 1
	}
	if n := nproc / backends; n > 1 {
		return n
	}
	return 1
}
