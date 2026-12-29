// Package systemone is the SystemOne decision engine: llama-server backends
// that answer typed questions through their /v1/systemone endpoint instead of
// generating text (TypeSafe-compatible, llama.cpp 0.6.0 and later). The
// process, the flags and the readiness rule are llama-server's — this engine
// is what makes the node treat a decision model as one: it names the model's
// modality so the mesh keeps chat requests away, it serves the decision
// request path unchanged, and it refuses a checkpoint that is not a decision
// model before a backend ever starts.
//
// The endpoint itself follows the TypeSafe API: a POST carries a `state` and
// a map of typed `questions` (choice, score, noul), and the reply is one JSON
// document of answers with a usage block whose output_tokens is always 0.
// Streaming does not exist, so a decision request never touches the SSE
// machinery, earns no time-to-first-token sample, and shares no KV session:
// one request, one batch, one document.
//
// Two llama.cpp rules shape what the node must believe:
//
//   - A server started on a decision-only checkpoint (clef among them)
//     serves /v1/systemone and refuses text generation outright, so the
//     backend's modality is decision, never text. A checkpoint that is both
//     (granite-switch and friends) answers both and belongs to the llamacpp
//     engine: its backends take chat, which is the only thing the mesh can
//     promise for text.
//   - The whole prompt of clef-family models is evaluated in one batch, so
//     an operator sizing context past the server's default --ubatch-size
//     must raise it in models[].args; the engine does not second-guess the
//     server's own batch defaults, which load a full-slot prompt fine.
package systemone

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/hostinfo"
	"github.com/janit/viiwork/v2/meshapi"
)

// Name is how this engine is named in models[].engine and how its
// configuration block is named.
const Name = "systemone"

func init() { engine.Register(New()) }

var (
	_ engine.Engine           = (*Engine)(nil)
	_ engine.ModalityReporter = (*Engine)(nil)
	_ engine.ImageReader      = (*Engine)(nil)
	_ engine.Versioner        = (*Engine)(nil)
)

// Engine runs llama-server for decision checkpoints. The function fields fix
// the host in tests.
type Engine struct {
	client    *http.Client
	nproc     func() int
	totalRAM  func() int64
	modelSize func(path string) (int64, error)
	// help reports what a llama-server binary's --help says about the
	// spellings this engine chooses between. nil in tests means the pinned
	// build.
	help func(binary string) helpFacts
}

// New returns the engine for this host. Its HTTP client is sized like the
// llamacpp engine's: probes and load polls run one at a time per backend, and
// every one is bounded by its caller's context.
func New() *Engine {
	return &Engine{
		client: &http.Client{Transport: &http.Transport{
			MaxIdleConns:    100,
			IdleConnTimeout: 30 * time.Second,
		}},
		nproc:     hostinfo.PhysicalCPUs,
		totalRAM:  hostinfo.TotalRAMBytes,
		modelSize: modelTotalSize,
		help:      cachedHelp,
	}
}

func (e *Engine) Name() string { return Name }

// DisplayName is the project's own spelling.
func (e *Engine) DisplayName() string { return "System One" }

// ModelModality declares every backend of this engine a decision model: the
// engine exists for the checkpoints that answer /v1/systemone, and the server
// on such a checkpoint refuses text generation anyway. The node publishes
// this on capacity, status and the fleet view, which is what keeps chat
// requests away and brings decision requests only here.
func (e *Engine) ModelModality(engine.Spec) string { return meshapi.ModalityDecision }

// DefaultStartupTimeout is the llama.cpp figure: a decision checkpoint is a
// GGUF read by the same loader.
func (e *Engine) DefaultStartupTimeout() time.Duration { return 10 * time.Minute }

// mallocEnv is the llamacpp engine's heap-fragmentation fix, for the same
// long-lived llama-server processes.
var mallocEnv = []string{
	"MALLOC_MMAP_THRESHOLD_=65536",
	"MALLOC_TRIM_THRESHOLD_=65536",
	"MALLOC_ARENA_MAX=4",
}

// Command builds the llama-server command line for one decision backend. The
// model's own args come last, so an operator's flag wins: llama.cpp takes the
// last occurrence of a repeated flag.
func (e *Engine) Command(s engine.Spec) (engine.Command, error) {
	o, err := options(s)
	if err != nil {
		return engine.Command{}, fmt.Errorf("systemone: model %s: %w", s.Name, err)
	}

	// A decision model is a GGUF file; a directory can never load.
	if fi, err := os.Stat(s.Path); err == nil && fi.IsDir() {
		return engine.Command{}, fmt.Errorf("systemone: model %s: %s is a directory; decision models are single GGUF files", s.Name, s.Path)
	}

	parallel := max(s.Parallel, 1)

	args := []string{
		"--model", s.Path,
		// --alias makes the backend answer to the model's name (C7).
		"--alias", s.Name,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(s.Port),
		// v2 context is per slot; llama.cpp divides --ctx-size across slots.
		"--ctx-size", strconv.Itoa(s.Context * parallel),
		"--parallel", strconv.Itoa(parallel),
	}
	if len(s.GPUs) == 0 {
		args = append(args, "--n-gpu-layers", "0")
	} else {
		args = append(args, "--n-gpu-layers", "-1")
	}
	// --slots enables /slots, which Load reads. Logging follows the same
	// rule as the llamacpp engine: keep errors, drop the per-request noise,
	// and trust --log-disable on builds whose --log-verbosity 1 also opens
	// debug bodies (prompts would reach the node's log).
	facts := pinnedBuild
	if e.help != nil {
		facts = e.help(o.Binary)
	}
	if facts.levelLogs {
		args = append(args, "--slots", "--log-verbosity", "1")
	} else {
		args = append(args, "--slots", "--log-disable")
	}

	if !hasAnyArg(s.Args, "--threads", "-t") {
		threads := o.Threads
		if threads == 0 {
			threads = autoThreads(e.nproc(), max(s.Backends, 1))
		}
		args = append(args, "--threads", strconv.Itoa(threads))
	}

	// The llamacpp engine's page-cache guard, for the same reason: a decision
	// checkpoint at 80% of host RAM thrashes the machine for the whole
	// backend's life when mmap-loaded. A state-heavy model is exactly the
	// model an operator gives a big context, and a big context is what a
	// long state needs.
	if !hasAnyArg(s.Args, "--mmap", "--no-mmap", "--load-mode", "-lm") {
		if size, err := e.modelSize(s.Path); err == nil && needsNoMmap(size, e.totalRAM()) {
			if facts.loadMode {
				args = append(args, "--load-mode", "none")
			} else {
				args = append(args, "--no-mmap")
			}
		}
	}

	if o.Mmproj != "" {
		if _, err := os.Stat(o.Mmproj); err != nil {
			return engine.Command{}, fmt.Errorf("systemone: model %s: systemone.mmproj %s: %w", s.Name, o.Mmproj, err)
		}
		args = append(args, "--mmproj", o.Mmproj)
	}

	for _, a := range s.Args {
		if facts.loadMode && !facts.noMmap {
			switch a {
			case "--mmap":
				args = append(args, "--load-mode", "mmap")
				continue
			case "--no-mmap":
				args = append(args, "--load-mode", "none")
				continue
			}
		}
		args = append(args, a)
	}
	return engine.Command{
		Path: o.Binary,
		Args: args,
		Env:  slices.Clone(mallocEnv),
	}, nil
}

// ReadsImages answers from the launch, not from the network: llama-server
// reads a question's image only when a projector was given with it, and a
// decision request with an image against a backend that has none is answered
// 501. So mmproj means yes, and its absence is a no worth publishing — an
// image question goes to a backend that says yes while one exists, and an
// older node's "cannot say" never outranks that.
func (e *Engine) ReadsImages(_ context.Context, s engine.Spec, _ string) (reads, ok bool, err error) {
	o, err := options(s)
	if err != nil {
		return false, false, err
	}
	return o.Mmproj != "", true, nil
}

// The helpers below are the llamacpp engine's, re-implemented rather than
// imported: engines stand alone (C7), and a shared library of llama-server
// flags would make one engine's rename another engine's surprise.

func hasAnyArg(args []string, flags ...string) bool {
	for _, a := range args {
		if slices.Contains(flags, a) {
			return true
		}
	}
	return false
}

// autoThreads is the llamacpp engine's fair share: a model's backends divide
// the physical cores (hostinfo.PhysicalCPUs), so ten backends do not each
// take half the machine.
func autoThreads(nproc, backends int) int {
	t := nproc / max(backends, 1)
	return max(t, 1)
}

// helpFacts is what a llama-server's --help says about the logging and
// model-loading spellings this engine has to choose between.
type helpFacts struct{ levelLogs, loadMode, noMmap bool }

// pinnedBuild is the capability baseline used when tests do not probe a
// binary: current llama.cpp supports level logging and --load-mode.
var pinnedBuild = helpFacts{levelLogs: true, loadMode: true}

// unknownBuild assumes the new node-generated spellings, but leaves an
// operator's old mmap flags alone: a missing or unrunnable binary says
// nothing about which spelling that binary reads.
var unknownBuild = helpFacts{loadMode: true, noMmap: true}

// helpRetry is how long a failed probe stands before the binary is asked
// again.
var helpRetry = 30 * time.Second

var (
	helpCache  sync.Map // binary path -> helpFacts
	helpFailed sync.Map // binary path -> time.Time of the last failed probe
	helpLocks  sync.Map // binary path -> *sync.Mutex: one probe at a time per binary
)

// cachedHelp asks a binary's --help once per process.
func cachedHelp(binary string) helpFacts {
	if v, ok := helpCache.Load(binary); ok {
		return v.(helpFacts)
	}
	mu, _ := helpLocks.LoadOrStore(binary, new(sync.Mutex))
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if v, ok := helpCache.Load(binary); ok {
		return v.(helpFacts)
	}
	if at, ok := helpFailed.Load(binary); ok && time.Since(at.(time.Time)) < helpRetry {
		return unknownBuild
	}
	out := helpOutput(binary)
	f := helpFacts{levelLogs: levelList(out), loadMode: strings.Contains(out, "--load-mode"), noMmap: strings.Contains(out, "--no-mmap")}
	if !f.loadMode && !f.levelLogs {
		// Not a llama-server --help: missing, unrunnable, or timed out.
		helpFailed.Store(binary, time.Now())
		return unknownBuild
	}
	helpFailed.Delete(binary)
	helpCache.Store(binary, f)
	return f
}

// helpLimit caps the retained --help output.
const helpLimit = 1 << 20

func helpOutput(binary string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--help")
	cmd.WaitDelay = time.Second
	out := &capWriter{left: helpLimit}
	cmd.Stdout, cmd.Stderr = out, out
	_ = cmd.Run() // some builds exit non-zero after printing; the text is the evidence
	return out.b.String()
}

// capWriter keeps the first left bytes written to it.
type capWriter struct {
	b    strings.Builder
	left int
}

func (w *capWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.left)
	w.b.Write(p[:n])
	w.left -= n
	return len(p), nil
}

// levelList reports whether --help lists --log-verbosity's levels.
func levelList(help string) bool {
	return strings.Contains(help, "- 1: error")
}
