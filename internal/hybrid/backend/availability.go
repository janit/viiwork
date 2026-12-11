package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/janit/viiwork/v2/internal/hybrid"
	"github.com/janit/viiwork/v2/meshapi"
)

// availPollInterval is how often the watcher asks the node who serves what.
// Against a 15-minute fail_after it is fine-grained enough, and the two
// reads are cheap: both are answered from memory the node already holds.
const availPollInterval = 15 * time.Second

// availability watches every model the rules call and remembers since when
// each has been unavailable: no fresh host with a slot for it, or, for an
// alias, none for the alias's own target (an alias that only resolves to a
// fallback is the silent fallback this exists to surface). A model
// unavailable for the rules' fail_after is failed, and a request that needs
// it is refused with a 500 that names it.
//
// A poll that cannot read the node changes nothing: "cannot say" is not
// "unavailable".
type availability struct {
	api       string
	client    *http.Client
	failAfter time.Duration
	models    []string
	now       func() time.Time
	logf      func(format string, args ...any)

	mu        sync.Mutex
	downSince map[string]time.Time
	// via is the alias target a model was checked through, for the message.
	via map[string]string
}

func newAvailability(api string, rules *hybrid.Rules, now func() time.Time, logf func(string, ...any)) *availability {
	seen := map[string]bool{}
	var models []string
	for _, s := range rules.Steps {
		if s.IsCall() && !seen[s.Model] {
			seen[s.Model] = true
			models = append(models, s.Model)
		}
	}
	sort.Strings(models)
	return &availability{
		api:       api,
		client:    &http.Client{Timeout: 5 * time.Second},
		failAfter: rules.FailAfter,
		models:    models,
		now:       now,
		logf:      logf,
		downSince: map[string]time.Time{},
		via:       map[string]string{},
	}
}

// run polls until ctx ends.
func (a *availability) run(ctx context.Context) {
	t := time.NewTicker(availPollInterval)
	defer t.Stop()
	for {
		_ = a.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// poll reads the node's fleet view and alias table once and updates every
// watched model's state.
func (a *availability) poll(ctx context.Context) error {
	var fleet meshapi.FleetCapacityResponse
	if err := a.get(ctx, meshapi.PathFleetCapacity, &fleet); err != nil {
		return err
	}
	var aliases meshapi.AliasesResponse
	if err := a.get(ctx, meshapi.PathAliases, &aliases); err != nil {
		return err
	}
	slots := map[string]int{}
	for _, m := range fleet.Models {
		slots[m.Name] = m.Slots
	}
	target := map[string]string{}
	for _, al := range aliases.Aliases {
		target[al.Name] = al.Target
	}
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, m := range a.models {
		check := m
		if t, ok := target[m]; ok {
			check = t
			a.via[m] = t
		} else {
			delete(a.via, m)
		}
		_, wasDown := a.downSince[m]
		up := slots[check] > 0
		switch {
		case up && wasDown:
			delete(a.downSince, m)
			a.logf("availability: %s is served again", a.describeLocked(m))
		case !up && !wasDown:
			a.downSince[m] = now
			a.logf("availability: %s has no host serving it; requests that need it fail after %s", a.describeLocked(m), a.failAfter)
		}
	}
	return nil
}

func (a *availability) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.api+path, nil)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// failed reports whether model has been unavailable for fail_after, with the
// sentence that says so.
func (a *availability) failed(model string) (string, bool) {
	if a == nil || a.failAfter <= 0 {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	since, down := a.downSince[model]
	if !down || a.now().Sub(since) < a.failAfter {
		return "", false
	}
	return fmt.Sprintf("%s has had no host serving it since %s (over %s)",
		a.describeLocked(model), since.UTC().Format("2006-01-02 15:04:05 UTC"), a.failAfter), true
}

func (a *availability) describeLocked(model string) string {
	if t, ok := a.via[model]; ok && t != model {
		return fmt.Sprintf("%s (alias of %s)", model, t)
	}
	return model
}
