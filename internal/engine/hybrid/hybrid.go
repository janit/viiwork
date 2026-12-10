// Package hybrid is the hybrid engine: models whose backend is a small Go
// process with no weights that runs a rule program over a group of real mesh
// endpoints. The backend is the node's own binary (`viiwork hybrid-backend`,
// the alias/top pattern in cmd/viiwork/main.go), because release archives
// ship only viiwork and viiwork-accept — a new cmd/ would never reach nodes.
//
// models[].path is the operator's rules file (the strata precedent: the path
// is config, not weights, and the node does not interpret it). The engine
// validates it before a backend starts, so bad rules refuse the model up
// front rather than failing at the first request.
//
// A hybrid is a text model: it answers chat, earns capacity reports, can be
// an alias target and is forwarded to like any other model. The rule program
// and its keys are specified in docs/hybrid.md.
package hybrid

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/hybrid"
)

// Name is how this engine is named in models[].engine and how its
// configuration block is named.
const Name = "hybrid"

func init() { engine.Register(New()) }

var (
	_ engine.Engine           = (*Engine)(nil)
	_ engine.OptionsValidator = (*Engine)(nil)
	_ engine.CPURunner        = (*Engine)(nil)
	_ engine.DisplayNamer     = (*Engine)(nil)
)

// Engine holds no per-backend state: one is registered from init and shared
// by every model on the node.
type Engine struct {
	client *http.Client
}

// New returns the engine. Its client is sized for probes and load polls,
// one at a time per backend, each bounded by its caller's context.
func New() *Engine {
	return &Engine{client: &http.Client{Transport: &http.Transport{
		MaxIdleConns:    10,
		IdleConnTimeout: 30 * time.Second,
	}}}
}

func (e *Engine) Name() string { return Name }

// DisplayName is the project's own spelling.
func (e *Engine) DisplayName() string { return "Hybrid" }

// RunsOnCPU: a hybrid has no weights and no cards; its backend is a Go
// process calling other models over the node's API.
func (e *Engine) RunsOnCPU() bool { return true }

// DefaultStartupTimeout is 30 seconds: there are no weights to read, and a
// backend that misses it is respawned like any other, for free.
func (e *Engine) DefaultStartupTimeout() time.Duration { return 30 * time.Second }

// Command builds the backend's command line: the node's own binary, launched
// as `hybrid-backend`, bound to the loopback port the node assigned. The
// node's API URL travels in the environment (VIIWORK_SELF_API, which the
// node puts on every engine process); the rules file, the model's name and
// the slot count are flags. The operator's args come last, as everywhere.
func (e *Engine) Command(s engine.Spec) (engine.Command, error) {
	// The rules are checked here as well as by ValidateOptions: Command is
	// what a backend launch goes through, and a rules file edited between
	// validation and launch must not start a backend that fails at its first
	// request.
	if err := loadAndValidate(s); err != nil {
		return engine.Command{}, err
	}
	api := os.Getenv("VIIWORK_SELF_API")
	if api == "" {
		return engine.Command{}, fmt.Errorf("hybrid: model %s: VIIWORK_SELF_API is not set: the node did not hand the backend its own API URL", s.Name)
	}
	args := []string{
		"hybrid-backend",
		"--rules", s.Path,
		"--listen", "127.0.0.1:" + strconv.Itoa(s.Port),
		"--api", api,
		"--name", s.Name,
		"--parallel", strconv.Itoa(max(s.Parallel, 1)),
	}
	args = append(args, s.Args...)
	exe, err := os.Executable()
	if err != nil {
		return engine.Command{}, fmt.Errorf("hybrid: model %s: %w", s.Name, err)
	}
	return engine.Command{Path: exe, Args: args}, nil
}

// loadAndValidate re-runs the full validation with the model's own name as
// the loop guard's self.
func loadAndValidate(s engine.Spec) error {
	rules, err := hybrid.Load(s.Path)
	if err != nil {
		return fmt.Errorf("hybrid: model %s: %s: %w", s.Name, s.Path, err)
	}
	if err := rules.Validate(s.Name); err != nil {
		return fmt.Errorf("hybrid: model %s: %s: %w", s.Name, s.Path, err)
	}
	return nil
}

// Probe asks the backend's /health. A 200 is ready — there is nothing to
// load, so a backend that answers is a backend that serves. A transport
// failure is an error (the supervisor's respawn path); any other status is
// "not ready" with the status as the reason.
func (e *Engine) Probe(ctx context.Context, addr string) (engine.Probe, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return engine.Probe{}, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return engine.Probe{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return engine.Probe{Ready: true, Progress: -1}, nil
	}
	return engine.Probe{Progress: -1, Reason: fmt.Sprintf("health returned HTTP %d", resp.StatusCode)}, nil
}

// Load is immediate: the backend has no weights and no load phase, and the
// slots it will serve are exactly the model's parallel.
func (e *Engine) Load(_ context.Context, s engine.Spec, _ string) (engine.Load, error) {
	return engine.Load{Slots: max(s.Parallel, 1), CtxPerSlot: int64(s.Context)}, nil
}

// ValidateOptions enforces the rules about the model's entry: the path must
// be a readable rules file that loads and validates, with the loop guard's
// self set to the model's name. Bad rules refuse the model before a backend
// starts (the strata discipline). A rule that needs the file tolerates its
// absence only where validation runs before the file exists — here the file
// IS the model, so a missing one is refused (unlike the wizard's mmproj
// case, this engine has nothing else to check).
func (e *Engine) ValidateOptions(path string, s engine.Spec) error {
	if err := loadAndValidate(s); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
