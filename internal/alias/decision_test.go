package alias

import (
	"errors"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/internal/api"
	"github.com/janit/viiwork/v2/meshapi"
)

// decisionRow is a model entry published under the decision modality.
func decisionRow(name string, healthy int) meshapi.ModelCapacity {
	m := model(name, healthy)
	m.Engine = "systemone"
	m.Modality = meshapi.ModalityDecision
	return m
}

// decisionFx is the resolver fixture over given local rows and peer reports,
// without newResolverFx's stock models.
func decisionFx(t *testing.T, local []meshapi.ModelCapacity, reports fakeReports) *resolverFx {
	t.Helper()
	clk := newClock()
	fx := &resolverFx{
		store: openTest(t, t.TempDir(), clk),
		local: &fakeLocal{models: local},
		logs:  &logLines{},
		clock: clk,
	}
	served := NewServedView("gb1", fx.local, reports, 3*time.Second, clk.now)
	fx.resolver = NewResolver(fx.store, served, nil, fx.logs.logf)
	return fx
}

func TestResolveDecision(t *testing.T) {
	now := newClock().now()
	peers := func() fakeReports {
		return fakeReports{
			{Node: "P", Received: now, Models: []meshapi.ModelCapacity{decisionRow("clef", 1), model("tg", 1)}},
			{Node: "Q", Received: now.Add(-time.Minute), Models: []meshapi.ModelCapacity{decisionRow("clef-stale", 1)}},
		}
	}

	t.Run("target listed as a decision model", func(t *testing.T) {
		fx := decisionFx(t, nil, peers())
		mustSet(t, fx.store, "judge", "clef")
		if m, a, err := fx.resolver.ResolveDecision("judge"); err != nil || m != "clef" || a != "judge" {
			t.Errorf("= (%q, %q, %v)", m, a, err)
		}
		// A stale listing still names it: the router holds the freshness
		// rule, the resolver only the kind.
		mustSet(t, fx.store, "stale-judge", "clef-stale")
		if m, _, err := fx.resolver.ResolveDecision("stale-judge"); err != nil || m != "clef-stale" {
			t.Errorf("stale: = (%q, %v)", m, err)
		}
	})

	t.Run("a text target is still the answer — the router refuses it", func(t *testing.T) {
		fx := decisionFx(t, nil, peers())
		mustSet(t, fx.store, "chat", "tg")
		if m, a, err := fx.resolver.ResolveDecision("chat"); err != nil || m != "tg" || a != "chat" {
			t.Errorf("= (%q, %q, %v), want the target named so the request gets the 400", m, a, err)
		}
	})

	t.Run("fallbacks are decision-listed only", func(t *testing.T) {
		fx := decisionFx(t, nil, peers())
		// tg is served as text and clef is served as decision: a question
		// takes the decision fallback, never the text one.
		mustSet(t, fx.store, "triage", "nosuch", "tg", "clef")
		if m, _, err := fx.resolver.ResolveDecision("triage"); err != nil || m != "clef" {
			t.Errorf("= (%q, %v), want clef", m, err)
		}
		// A text-only fallback chain is unresolved, not quietly answered.
		mustSet(t, fx.store, "textonly", "nosuch", "tg")
		_, _, err := fx.resolver.ResolveDecision("textonly")
		var re *api.ResolveError
		if !errors.As(err, &re) || re.Status != 503 ||
			re.Message != "alias textonly: no node serves nosuch or its fallbacks" {
			t.Errorf("err = %#v", err)
		}
		// The text resolver still prefers the served text fallback: the two
		// resolvers differ exactly in the modality rule.
		if m, _, err := fx.resolver.Resolve("textonly"); err != nil || m != "tg" {
			t.Errorf("Resolve(textonly) = (%q, %v), want tg", m, err)
		}
	})

	t.Run("a decision-listed but unserved fallback is not offered", func(t *testing.T) {
		fx := decisionFx(t, nil, peers())
		mustSet(t, fx.store, "cold", "nosuch", "clef-stale")
		_, _, err := fx.resolver.ResolveDecision("cold")
		var re *api.ResolveError
		if !errors.As(err, &re) || re.Status != 503 {
			t.Errorf("err = %#v, want 503", err)
		}
	})

	t.Run("a served-but-full local target queues, not falls back", func(t *testing.T) {
		fx := decisionFx(t, []meshapi.ModelCapacity{decisionRow("clef", 1)}, nil)
		fx.local.mu.Lock()
		fx.local.models[0].Busy = 1
		fx.local.mu.Unlock()
		mustSet(t, fx.store, "judge", "clef", "clef")
		if m, _, err := fx.resolver.ResolveDecision("judge"); err != nil || m != "clef" {
			t.Errorf("= (%q, %v)", m, err)
		}
	})

	t.Run("served anywhere is enough — placement is the router's", func(t *testing.T) {
		// The name is configured here as text and listed as decision by a
		// peer: the resolver names the target, and the router's own modality
		// rule sends the question to the peer rather than this node's text
		// backends (or refuses it if there is no such peer).
		fx := decisionFx(t, []meshapi.ModelCapacity{model("clef", 1)}, peers())
		mustSet(t, fx.store, "judge", "clef")
		if m, a, err := fx.resolver.ResolveDecision("judge"); err != nil || m != "clef" || a != "judge" {
			t.Errorf("= (%q, %q, %v)", m, a, err)
		}
	})

	t.Run("not an alias, and shadowed, answer as themselves", func(t *testing.T) {
		fx := decisionFx(t, []meshapi.ModelCapacity{model("tg", 1)}, peers())
		if m, a, err := fx.resolver.ResolveDecision("clef"); err != nil || m != "clef" || a != "" {
			t.Errorf("real name: = (%q, %q, %v)", m, a, err)
		}
		mustSet(t, fx.store, "tg", "clef") // shadowed by a real model
		if m, a, err := fx.resolver.ResolveDecision("tg"); err != nil || m != "tg" || a != "" {
			t.Errorf("shadowed: = (%q, %q, %v)", m, a, err)
		}
	})

	t.Run("a view that cannot speak modality falls back to the ordinary pick", func(t *testing.T) {
		clk := newClock()
		fx := &resolverFx{store: openTest(t, t.TempDir(), clk), local: &fakeLocal{}, logs: &logLines{}, clock: clk}
		fx.resolver = NewResolver(fx.store, blindView{exists: map[string]bool{"clef": true}, served: map[string]bool{"clef": true}}, nil, fx.logs.logf)
		mustSet(t, fx.store, "judge", "clef")
		if m, a, err := fx.resolver.ResolveDecision("judge"); err != nil || m != "clef" || a != "judge" {
			t.Errorf("= (%q, %q, %v)", m, a, err)
		}
	})
}

// blindView is a ServedView without any modality method — an embedding from
// another program that has not seen the capability.
type blindView struct {
	exists, served map[string]bool
}

func (b blindView) Exists(model string) bool { return b.exists[model] }
func (b blindView) Served(model string) bool { return b.served[model] }
