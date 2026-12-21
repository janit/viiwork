// Package remote is the remote engine: a model served by an OpenAI-compatible
// server that is not a node (a rented GPU, a hosted API, a box outside the
// mesh), published on the mesh under the model's name like any other model.
//
// The backend is the node's own binary run as `viiwork remote-backend`
// (internal/remote), a forwarding proxy with no weights and no cards: it
// rewrites the request's model name, adds the upstream's key and relays the
// reply. models[].path is the upstream's base URL (the strata and hybrid
// precedent: a path that is not weights is the model's own configuration),
// so a model that moves to another upstream is a new performance key.
package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
	rbackend "github.com/janit/viiwork/v2/internal/remote"
)

// Name is how this engine is named in models[].engine and how its
// configuration block is named.
const Name = "remote"

func init() { engine.Register(New()) }

var (
	_ engine.Engine           = (*Engine)(nil)
	_ engine.OptionsValidator = (*Engine)(nil)
	_ engine.CPURunner        = (*Engine)(nil)
	_ engine.DisplayNamer     = (*Engine)(nil)
)

// Options is the model's `remote:` block.
type Options struct {
	// Model is the upstream's name for the model; models[].name when empty.
	Model string `yaml:"model"`
	// APIKeyEnv names the environment variable holding the upstream's key.
	// The key itself never goes in the config file.
	APIKeyEnv string `yaml:"api_key_env"`
	// HeaderTimeout bounds the wait for the upstream's response headers
	// (its queue and prefill). Default 5m.
	HeaderTimeout time.Duration `yaml:"header_timeout"`
}

func options(s engine.Spec) (Options, error) {
	var o Options
	if err := engine.DecodeOptions(s, &o); err != nil {
		return o, err
	}
	if err := rbackend.CheckBaseURL(s.Path); err != nil {
		return o, fmt.Errorf("path is the upstream's base URL: %w", err)
	}
	if o.Model == "" {
		o.Model = s.Name
	}
	if o.HeaderTimeout < 0 {
		return o, errors.New("remote.header_timeout must not be negative")
	}
	return o, nil
}

// Engine holds no per-backend state.
type Engine struct{ client *http.Client }

// New returns the engine.
func New() *Engine {
	return &Engine{client: &http.Client{Transport: &http.Transport{
		MaxIdleConns: 10, IdleConnTimeout: 30 * time.Second,
	}}}
}

func (e *Engine) Name() string        { return Name }
func (e *Engine) DisplayName() string { return "Remote" }

// RunsOnCPU: the backend is a proxy; the GPUs are the upstream's.
func (e *Engine) RunsOnCPU() bool { return true }

// DefaultStartupTimeout: the backend starts in milliseconds.
func (e *Engine) DefaultStartupTimeout() time.Duration { return 30 * time.Second }

// Command runs `viiwork remote-backend`. The key is not on the command line
// (which any user on the host can read): the backend reads the variable
// api_key_env names from the environment it inherits from the node.
func (e *Engine) Command(s engine.Spec) (engine.Command, error) {
	o, err := options(s)
	if err != nil {
		return engine.Command{}, fmt.Errorf("remote: model %s: %w", s.Name, err)
	}
	if o.APIKeyEnv != "" {
		if _, inModel := s.Env[o.APIKeyEnv]; !inModel && os.Getenv(o.APIKeyEnv) == "" {
			return engine.Command{}, fmt.Errorf("remote: model %s: remote.api_key_env names %s, which is not set in the node's environment", s.Name, o.APIKeyEnv)
		}
	}
	args := []string{
		"remote-backend",
		"--listen", "127.0.0.1:" + strconv.Itoa(s.Port),
		"--name", s.Name,
		"--base-url", s.Path,
		"--model", o.Model,
		"--parallel", strconv.Itoa(max(s.Parallel, 1)),
	}
	if o.APIKeyEnv != "" {
		args = append(args, "--key-env", o.APIKeyEnv)
	}
	if o.HeaderTimeout > 0 {
		args = append(args, "--header-timeout", o.HeaderTimeout.String())
	}
	args = append(args, s.Args...)
	exe, err := os.Executable()
	if err != nil {
		return engine.Command{}, fmt.Errorf("remote: model %s: %w", s.Name, err)
	}
	return engine.Command{Path: exe, Args: args}, nil
}

// Probe asks the backend's /health. It says the proxy is up, not that the
// upstream is: an unreachable upstream answers each request 502 instead.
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

// Load reports the node's intent: the upstream's occupancy is not visible
// from here, and its context is what the operator says it is.
func (e *Engine) Load(_ context.Context, s engine.Spec, _ string) (engine.Load, error) {
	return engine.Load{Slots: max(s.Parallel, 1), CtxPerSlot: int64(s.Context)}, nil
}

// ValidateOptions checks the block. Whether the key's variable is set is
// checked at launch: validation also runs where the node's environment is
// not (the setup wizard).
func (e *Engine) ValidateOptions(path string, s engine.Spec) error {
	if _, err := options(s); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
