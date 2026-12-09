package route

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/meshapi"
)

// decisionCap is a peer's row for model "m" published as a decision model.
func decisionCap(slots, busy int) meshapi.ModelCapacity {
	m := capM(slots, busy, 1)
	m.Modality = meshapi.ModalityDecision
	return m
}

// decisionFixture is a modality fixture whose own modality for "m" is set,
// "" meaning the node says text, as a node without the hook says.
func decisionFixture(performance bool, localMod string) *fixture {
	f := modalityFixture(performance)
	f.router.c.LocalModality = func(model string) string {
		if model == "m" {
			return localMod
		}
		return ""
	}
	return f
}

// A decision request goes only to hosts that say decision: the text host
// keeps its free slots and its better score, and a full decision host is
// waited for rather than replaced by a text host, exactly the voice rule
// mirrored.
func TestDecisionRequestNeverGoesToTextHost(t *testing.T) {
	for _, perf := range []bool{false, true} {
		f := decisionFixture(perf, "")
		d := decisionCap(1, 0)
		d.TTFTOverheadMs, d.PrefillMsPer1k = 50, 50
		tx := capM(8, 0, 1)
		tx.TTFTOverheadMs, tx.PrefillMsPer1k = 1, 1
		f.reports.set(report("D", t0, 50*time.Millisecond, d), report("T", t0, time.Millisecond, tx))
		for _, req := range []Request{{Decision: true}, {Decision: true, Prefer: []string{"T"}}, {Decision: true, SessionKey: 42}} {
			l := f.pick(t, req)
			if got := l.Target().Node; got != "D" {
				t.Errorf("perf=%v %+v: node = %q, want D", perf, req, got)
			}
			l.Release()
		}
		// With the decision host full the request waits for it; it is not
		// handed to the free text host.
		f.reports.set(report("D", t0, 50*time.Millisecond, decisionCap(1, 1)), report("T", t0, time.Millisecond, capM(8, 0, 1)))
		if err := f.pickErr(Request{Decision: true}); !errors.Is(err, ErrNoFreeSlot) {
			t.Errorf("perf=%v: err = %v, want ErrNoFreeSlot", perf, err)
		}
		if _, _, err := f.router.Acquire(context.Background(), Request{Model: "m", Decision: true}); !errors.Is(err, ErrQueueTimeout) {
			t.Errorf("perf=%v: queued: err = %v, want ErrQueueTimeout", perf, err)
		}
	}
}

// A chat request named at a decision-only model is refused with the decision
// modality named — the v2.13 voice rule, one modality further.
func TestTextRequestToDecisionOnlyModelIsRefused(t *testing.T) {
	f := decisionFixture(false, "")
	f.reports.set(
		report("sloth", t0, time.Millisecond, decisionCap(2, 0)),
		report("gb2", t0, time.Millisecond, decisionCap(2, 0)),
		report("T", t0, time.Millisecond, meshapi.ModelCapacity{Name: "other", Slots: 1, HealthyBackends: 1}),
	)
	check := func(name string, req Request, nodes []string, host string) {
		t.Helper()
		err := f.pickErr(req)
		var me *ModalityError
		if !errors.Is(err, ErrNotText) || !errors.As(err, &me) {
			t.Fatalf("%s: err = %v, want ErrNotText", name, err)
		}
		if me.Model != "m" || me.Modality != meshapi.ModalityDecision || !reflect.DeepEqual(me.Nodes, nodes) || me.Host != host {
			t.Errorf("%s: %+v", name, *me)
		}
	}
	check("plain", Request{}, []string{"gb2", "sloth"}, "")
	check("pinned", Request{Host: "sloth"}, []string{"sloth"}, "sloth")
	check("pinned elsewhere", Request{Host: "T"}, []string{"gb2", "sloth"}, "")
	check("preferred", Request{Prefer: []string{"sloth"}}, []string{"gb2", "sloth"}, "")
	if _, _, err := f.router.Acquire(context.Background(), Request{Model: "m"}); !errors.Is(err, ErrNotText) {
		t.Errorf("Acquire: err = %v, want ErrNotText", err)
	}
	// A stale report still names the model: existence does not flap.
	f.clock.set(t0.Add(time.Minute))
	check("stale", Request{}, []string{"gb2", "sloth"}, "")
}

// The mirror: a /v1/systemone question named at a text-only model is refused
// with ErrNotDecision. Absent renders as text, and an unknown modality is
// neither, so it refuses too.
func TestDecisionRequestToTextOnlyModelIsRefused(t *testing.T) {
	f := decisionFixture(false, "")
	f.reports.set(report("T", t0, time.Millisecond, capM(4, 0, 1)))
	err := f.pickErr(Request{Decision: true})
	var me *ModalityError
	if !errors.Is(err, ErrNotDecision) || !errors.As(err, &me) {
		t.Fatalf("err = %v, want ErrNotDecision", err)
	}
	if me.Modality != meshapi.ModalityText || !reflect.DeepEqual(me.Nodes, []string{"T"}) {
		t.Errorf("me = %+v", *me)
	}
	if _, _, err := f.router.Acquire(context.Background(), Request{Model: "m", Decision: true}); !errors.Is(err, ErrNotDecision) {
		t.Errorf("Acquire: err = %v, want ErrNotDecision", err)
	}
	f.reports.set(report("X", t0, time.Millisecond, voiceCap(4, 0, "hologram")))
	if err := f.pickErr(Request{Decision: true}); !errors.Is(err, ErrNotDecision) {
		t.Errorf("hologram: err = %v, want ErrNotDecision", err)
	}
}

// This node's own modality decides which of its backends a request may reach:
// a chat request skips the local decision model, a decision request skips the
// local text model, and each goes where it belongs.
func TestLocalModalityGatesThisNode(t *testing.T) {
	f := decisionFixture(false, meshapi.ModalityDecision)
	f.local.add("m", newFakeBackend("m/0", 4))
	f.reports.set(report("T", t0, time.Millisecond, capM(4, 0, 1)))
	if got := target(t, f.pick(t, Request{})); got != "T" {
		t.Errorf("chat: target = %q, want T (the local decision model is not chat)", got)
	}
	if got := target(t, f.pick(t, Request{Decision: true})); got != "self" {
		t.Errorf("decision: target = %q, want self", got)
	}

	// A local text model refuses a decision request naming it, and names
	// itself in the refusal; the self-pin gets the refusal, not a slot.
	g := decisionFixture(false, "")
	g.local.add("m", newFakeBackend("m/0", 4))
	err := g.pickErr(Request{Decision: true})
	var me *ModalityError
	if !errors.Is(err, ErrNotDecision) || !errors.As(err, &me) {
		t.Fatalf("local text: err = %v, want ErrNotDecision", err)
	}
	if !reflect.DeepEqual(me.Nodes, []string{"self"}) || me.Modality != meshapi.ModalityText {
		t.Errorf("local text: %+v", *me)
	}
	if err := g.pickErr(Request{Decision: true, Host: "self"}); !errors.Is(err, ErrNotDecision) {
		t.Errorf("pin self: err = %v, want ErrNotDecision", err)
	}

	// Both wrong: the model is listed as decision here and there, so the
	// chat refusal names both.
	h := decisionFixture(false, meshapi.ModalityDecision)
	h.local.add("m", newFakeBackend("m/0", 4))
	h.reports.set(report("D", t0, time.Millisecond, decisionCap(4, 0)))
	err = h.pickErr(Request{})
	if !errors.As(err, &me) || !reflect.DeepEqual(me.Nodes, []string{"D", "self"}) {
		t.Fatalf("both wrong: err = %v, nodes want [D self]", err)
	}
}

// The pin cannot force a decision request onto the text host of a model that
// is also served as a decision model elsewhere.
func TestPinToDecisionHost(t *testing.T) {
	f := decisionFixture(false, "")
	f.local.add("m", newFakeBackend("m/0", 1))
	f.reports.set(report("D", t0, time.Millisecond, decisionCap(4, 0)), report("T", t0, time.Millisecond, capM(4, 0, 1)))
	if got := target(t, f.pick(t, Request{Decision: true, Host: "D"})); got != "D" {
		t.Errorf("pin D: %q", got)
	}
	var me *ModalityError
	if err := f.pickErr(Request{Decision: true, Host: "T"}); !errors.As(err, &me) || !reflect.DeepEqual(me.Nodes, []string{"T"}) {
		t.Fatalf("pin T: err = %v", err)
	}
	// Unpinned, only D may take the question.
	for range 6 {
		if got := target(t, f.pick(t, Request{Decision: true})); got != "D" {
			t.Fatal("routed a decision request to the text host")
		}
	}
}

// A queued decision request is refused once the decision host's report
// leaves, while a text host still lists the model — and the waiter keeps its
// want: a free text slot never satisfies it.
func TestQueuedWaiterGetsDecisionRefusal(t *testing.T) {
	f := decisionFixture(false, "")
	f.router.c.QueueTimeout = 5 * time.Second
	f.reports.set(
		report("D", t0, time.Millisecond, decisionCap(1, 1)),
		report("T", t0, time.Millisecond, capM(4, 4, 1)),
	)
	done := make(chan error, 1)
	go func() {
		_, _, err := f.router.Acquire(context.Background(), Request{Model: "m", Decision: true})
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for f.router.QueueLen("m") == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	// The decision host leaves; the text host opens its slots. A waiter who
	// had lost its Decision flag would take T.
	f.reports.set(report("T", t0, time.Millisecond, capM(4, 0, 1)))
	f.router.Wake()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNotDecision) {
			t.Errorf("err = %v, want ErrNotDecision", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter not completed")
	}

	// The flag survives the queue copy: with the decision host still listed
	// and full, the opened text host is never the waiter's answer.
	g := decisionFixture(false, "")
	g.reports.set(
		report("D", t0, time.Millisecond, decisionCap(1, 1)),
		report("T", t0, time.Millisecond, capM(4, 4, 1)),
	)
	if _, _, err := g.router.Acquire(context.Background(), Request{Model: "m", Decision: true}); !errors.Is(err, ErrQueueTimeout) {
		t.Errorf("queued beside a free text host: err = %v, want ErrQueueTimeout", err)
	}
}

// A decision host's "yes" about images must not hold an image request for a
// text fleet that says no: the class scan sees only hosts the request may
// reach.
func TestImageClassIgnoresDecisionHosts(t *testing.T) {
	f := newImgFixture(false)
	d := imgCap(4, 0, imgYesP)
	d.Modality = meshapi.ModalityDecision
	f.reports.set(report("D", t0, time.Millisecond, d), report("T", t0, time.Millisecond, imgCap(4, 0, imgNoP)))
	if err := f.pickErr(Request{Images: true}); !errors.Is(err, ErrNoImageInput) {
		t.Errorf("err = %v, want ErrNoImageInput", err)
	}
}
