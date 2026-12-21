package basalt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/janit/viiwork/v2/internal/engine"
)

// healthDoc is Basalt's /health.
//
// THE RULE TO CHECK TWICE: Basalt answers 200 with status "ok" WHILE IT LOADS.
// Readiness is `loaded`; `loading` and `percent` are the load's progress.
// Before the model is registered at all it answers 503 with status
// "starting".
type healthDoc struct {
	Status  string   `json:"status"`
	Service string   `json:"service"`
	Loaded  *bool    `json:"loaded"`
	Loading bool     `json:"loading"`
	Percent *float64 `json:"percent"`
	Images  *bool    `json:"images"`
}

func (e *Engine) getJSON(ctx context.Context, addr, path string, dst any) (status int, parsed bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return 0, false, err
	}
	// /metrics answers Prometheus text to a scraper's Accept and JSON otherwise.
	req.Header.Set("Accept", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, false, err
	}
	return resp.StatusCode, json.Unmarshal(body, dst) == nil, nil
}

// Probe reads /health. An answer is never an error.
func (e *Engine) Probe(ctx context.Context, addr string) (engine.Probe, error) {
	var h healthDoc
	status, parsed, err := e.getJSON(ctx, addr, "/health", &h)
	if err != nil {
		return engine.Probe{}, err
	}
	if !parsed || h.Status == "" {
		return engine.Probe{Progress: -1, Reason: fmt.Sprintf("not a Basalt /health document (HTTP %d)", status)}, nil
	}
	progress := -1.0
	if h.Percent != nil && *h.Percent >= 0 {
		progress = min(*h.Percent/100, 1)
	}
	switch {
	case status == http.StatusOK && h.Status == "ok" && h.Loaded != nil && *h.Loaded && !h.Loading:
		return engine.Probe{Ready: true, Progress: -1}, nil
	case h.Status == "starting":
		return engine.Probe{Phase: "starting", Progress: progress, Reason: "the server is starting"}, nil
	case h.Loading:
		return engine.Probe{Phase: "loading", Progress: progress, Reason: "loading the pack"}, nil
	}
	return engine.Probe{Progress: progress,
		Reason: fmt.Sprintf("not ready: status %s, loaded %v (HTTP %d)", h.Status, h.Loaded != nil && *h.Loaded, status)}, nil
}

type metricsDoc struct {
	Engine struct {
		MaxContext *int64 `json:"max_context"`
	} `json:"engine"`
	Live *struct {
		Slots *struct {
			Total      *int64 `json:"total"`
			Active     *int64 `json:"active"`
			QueueDepth *int64 `json:"queue_depth"`
		} `json:"slots"`
	} `json:"live"`
}

// Load reads the JSON /metrics: live.slots is what the scheduler granted
// (which can be fewer than --max-running asked for when memory runs short),
// how many run and how many wait. engine.max_context is the context every
// slot reaches. A document without the slot figures is an error, never idle.
func (e *Engine) Load(ctx context.Context, s engine.Spec, addr string) (engine.Load, error) {
	var m metricsDoc
	status, parsed, err := e.getJSON(ctx, addr, "/metrics", &m)
	if err != nil {
		return engine.Load{}, err
	}
	if status != http.StatusOK || !parsed || m.Live == nil || m.Live.Slots == nil || m.Live.Slots.Active == nil {
		return engine.Load{}, fmt.Errorf("basalt: /metrics (HTTP %d) carries no live.slots", status)
	}
	sl := m.Live.Slots
	l := engine.Load{Slots: max(s.Parallel, 1), Busy: int(max(*sl.Active, 0)), CtxPerSlot: int64(s.Context)}
	if sl.Total != nil && *sl.Total > 0 {
		l.Slots = int(*sl.Total)
	}
	if sl.QueueDepth != nil {
		l.Waiting = int(max(*sl.QueueDepth, 0))
	}
	if m.Engine.MaxContext != nil && *m.Engine.MaxContext > 0 {
		l.CtxPerSlot = *m.Engine.MaxContext
	}
	return l, nil
}

// ReadsImages is /health's images: whether the vision sidecar was started.
func (e *Engine) ReadsImages(ctx context.Context, _ engine.Spec, addr string) (reads, ok bool, err error) {
	var h healthDoc
	status, parsed, err := e.getJSON(ctx, addr, "/health", &h)
	if err != nil {
		return false, false, err
	}
	if status != http.StatusOK || !parsed || h.Images == nil {
		return false, false, nil
	}
	return *h.Images, true, nil
}
