package colibri

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/janit/viiwork/v2/internal/engine"
)

// healthDoc is the gateway's /health. Without an API key (Command clears it)
// every request is authenticated, so the document carries the scheduler,
// the context and the input modalities as well as the status.
//
// While the engine loads the gateway answers nothing at all: it binds its
// port first and serves only once the engine is up, so a probe in that window
// times out. Once serving, 200 with status "ok" is ready; 503 with
// "restarting" is the gateway starting a dead engine again (and admitting
// nothing meanwhile), and "engine_down" an engine that died with no restart.
type healthDoc struct {
	Status    string `json:"status"`
	Arch      string `json:"arch"`
	Scheduler *struct {
		Active   *int64 `json:"active"`
		Queued   *int64 `json:"queued"`
		Capacity *int64 `json:"capacity"`
	} `json:"scheduler"`
	KVSlots         *int64   `json:"kv_slots"`
	ContextTokens   *int64   `json:"context_tokens"`
	InputModalities []string `json:"input_modalities"`
}

func (e *Engine) health(ctx context.Context, addr string) (doc healthDoc, status int, parsed bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return healthDoc{}, 0, false, err
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return healthDoc{}, 0, false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return healthDoc{}, resp.StatusCode, false, err
	}
	if json.Unmarshal(body, &doc) != nil || doc.Status == "" {
		return healthDoc{}, resp.StatusCode, false, nil
	}
	return doc, resp.StatusCode, true, nil
}

// Probe reads /health. An answer is never an error, whatever it says.
func (e *Engine) Probe(ctx context.Context, addr string) (engine.Probe, error) {
	doc, status, parsed, err := e.health(ctx, addr)
	if err != nil {
		return engine.Probe{}, err
	}
	switch {
	case !parsed:
		return engine.Probe{Progress: -1,
			Reason: fmt.Sprintf("not a colibri /health document (HTTP %d)", status)}, nil
	case status == http.StatusOK && doc.Status == "ok":
		return engine.Probe{Ready: true, Progress: -1}, nil
	case doc.Status == "restarting":
		return engine.Probe{Phase: "restarting", Progress: -1,
			Reason: "the gateway is starting its engine again"}, nil
	case doc.Status == "engine_down":
		return engine.Probe{Progress: -1, Reason: "the engine is down"}, nil
	}
	return engine.Probe{Progress: -1,
		Reason: fmt.Sprintf("not ready: %s (HTTP %d)", doc.Status, status)}, nil
}

// Load reads the gateway's scheduler: active requests, the queue and the
// slot count it admits (the engine's own concurrency, read when it started,
// which can be lower than --kv-slots asked for). The context is the one the
// gateway resolved, per slot. A document without the scheduler is an error,
// not an idle backend.
func (e *Engine) Load(ctx context.Context, s engine.Spec, addr string) (engine.Load, error) {
	doc, status, parsed, err := e.health(ctx, addr)
	if err != nil {
		return engine.Load{}, err
	}
	if !parsed || status != http.StatusOK {
		return engine.Load{}, fmt.Errorf("colibri: /health answered HTTP %d without a serving document", status)
	}
	sc := doc.Scheduler
	if sc == nil || sc.Active == nil {
		return engine.Load{}, fmt.Errorf("colibri: /health carries no scheduler (is an API key set?)")
	}
	l := engine.Load{
		Slots:      max(s.Parallel, 1),
		Busy:       int(max(*sc.Active, 0)),
		CtxPerSlot: int64(s.Context),
	}
	if sc.Capacity != nil && *sc.Capacity > 0 {
		l.Slots = int(*sc.Capacity)
	}
	if sc.Queued != nil {
		l.Waiting = int(max(*sc.Queued, 0))
	}
	if doc.ContextTokens != nil && *doc.ContextTokens > 0 {
		l.CtxPerSlot = *doc.ContextTokens
	}
	return l, nil
}

// ReadsImages is /health's input_modalities, which the gateway derives from
// the family and from whether the engine loaded a vision tower. An older
// gateway that does not send the list cannot say.
func (e *Engine) ReadsImages(ctx context.Context, _ engine.Spec, addr string) (reads, ok bool, err error) {
	doc, status, parsed, err := e.health(ctx, addr)
	if err != nil {
		return false, false, err
	}
	if !parsed || status != http.StatusOK || doc.InputModalities == nil {
		return false, false, nil
	}
	return slices.Contains(doc.InputModalities, "image"), true, nil
}
