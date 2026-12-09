package systemone

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/janit/viiwork/v2/internal/engine"
)

// maxBody caps what is read from /health and /slots, as in the llamacpp
// engine.
const maxBody = 4 << 20

// get fetches http://<addr><path>. The caller's context is the only deadline.
func (e *Engine) get(ctx context.Context, addr, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return 0, nil, err
	}
	client := e.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// Probe asks /health, and then — only once it is up — /models, which is how
// a node knows the checkpoint it loaded is really a decision model. The rule:
//
//   - 503 is llama-server still loading the checkpoint (same contract as the
//     llamacpp engine), 200 with "ok" is up. Advertising a loading backend
//     would let a question reach a server that cannot answer one.
//   - Up is not yet ready here: the model list must say so. llama.cpp since
//     0.6.0 reports architecture.output_modalities from the GGUF header
//     without loading the model, and a checkpoint that is a decision model
//     lists "decisions" there. A chat checkpoint served under this engine
//     loads happily and answers 501 to every question — a backend that
//     probes ready, joins the mesh, and answers nothing is exactly the trap
//     C7 tells engines to close, so readiness includes the modality, and
//     the startup timeout is where an operator finds out.
//
// Only a transport failure is an error, which the supervisor treats as a
// hard failure (spec C2).
func (e *Engine) Probe(ctx context.Context, addr string) (engine.Probe, error) {
	status, _, err := e.get(ctx, addr, "/health")
	if err != nil {
		return engine.Probe{}, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusServiceUnavailable:
		return engine.Probe{Phase: "loading", Progress: -1}, nil
	default:
		return engine.Probe{Progress: -1, Reason: fmt.Sprintf("health returned HTTP %d", status)}, nil
	}
	return e.probeDecision(ctx, addr)
}

// probeDecision reads /models and decides readiness from the loaded
// checkpoint's output modalities. Called only after /health says ok, so
// llama-server has answered and the two fetches cannot disagree by race.
func (e *Engine) probeDecision(ctx context.Context, addr string) (engine.Probe, error) {
	status, body, err := e.get(ctx, addr, "/models")
	if err != nil {
		return engine.Probe{}, err
	}
	if status != http.StatusOK {
		return engine.Probe{Progress: -1, Reason: fmt.Sprintf("models returned HTTP %d", status)}, nil
	}
	var list struct {
		Data []struct {
			Architecture struct {
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return engine.Probe{Progress: -1, Reason: "models: " + err.Error()}, nil
	}
	// A single-model server lists exactly the model it loaded, so any entry
	// at all that answers questions makes this backend ready. (Probe has no
	// Spec, so it cannot match the name here — the mesh matches names on
	// /v1/models of the node, which carries the alias.)
	for _, m := range list.Data {
		for _, mod := range m.Architecture.OutputModalities {
			if mod == "decisions" {
				return engine.Probe{Ready: true, Progress: -1}, nil
			}
		}
	}
	// A build old enough to omit the field entirely is refused by the
	// Versioner gate long before here; an omission now means a chat
	// checkpoint, not an unknown.
	return engine.Probe{Progress: -1, Reason: "the loaded checkpoint is not a decision model (no decisions in output_modalities)"}, nil
}

// slotEntry is the part of a /slots entry this engine reads. A decision
// request occupies a slot for one batch and one pooled read: is_processing
// and n_ctx are the whole story, and next_token never appears.
type slotEntry struct {
	NCtx         int64 `json:"n_ctx"`
	IsProcessing bool  `json:"is_processing"`
}

// Load reads occupancy from /slots. As in the llamacpp engine, the engine
// reports Slots and CtxPerSlot itself: what /slots says is what the backend
// will serve, and a clamped context is exactly what the node should publish
// rather than hide.
func (e *Engine) Load(ctx context.Context, _ engine.Spec, addr string) (engine.Load, error) {
	status, body, err := e.get(ctx, addr, "/slots")
	if err != nil {
		return engine.Load{}, err
	}
	if status != http.StatusOK {
		// 501 when llama-server was started without --slots.
		return engine.Load{}, fmt.Errorf("slots returned HTTP %d", status)
	}
	var slots []slotEntry
	if err := json.Unmarshal(body, &slots); err != nil {
		return engine.Load{}, fmt.Errorf("decoding /slots: %w", err)
	}
	var load engine.Load
	load.Slots = len(slots)
	for _, s := range slots {
		load.CtxPerSlot = max(load.CtxPerSlot, s.NCtx)
		if s.IsProcessing {
			load.Busy++
		}
	}
	return load, nil
}
