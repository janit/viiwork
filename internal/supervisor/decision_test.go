package supervisor

import (
	"net/http"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/internal/config"
	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/meshapi"
)

// decisionEngine is the fake engine plus engine.ModalityReporter, under its
// own name so that every other test's engine stays one that cannot say.
type decisionEngine struct{ fakeEngine }

func (*decisionEngine) ModelModality(engine.Spec) string { return meshapi.ModalityDecision }

func init() {
	engine.Register(&decisionEngine{fakeEngine{name: "fake-decision", client: &http.Client{}}})
}

func decisionModel(name string) config.Model {
	m := fakeModel(name, []int{0})
	m.Engine = "fake-decision"
	return m
}

func modView(state State, mod string) backendView {
	return backendView{State: state, Modality: mod}
}

// The modality is a static answer about the Spec, not a live reading, so it
// counts whatever the backend's health is — unlike the image answer, whose
// healthy-only rule modelImages keeps.
func TestModelModalityIsWhatBackendsAgreeOn(t *testing.T) {
	cases := []struct {
		name  string
		views []backendView
		want  string
	}{
		{"no backend", nil, ""},
		{"a starting backend knows itself", []backendView{modView(StateStarting, meshapi.ModalityDecision)}, meshapi.ModalityDecision},
		{"an unhealthy one too", []backendView{modView(StateUnhealthy, meshapi.ModalityDecision), modView(StateHealthy, meshapi.ModalityDecision)}, meshapi.ModalityDecision},
		{"a dead one still is what it loads", []backendView{modView(StateDead, meshapi.ModalityDecision)}, meshapi.ModalityDecision},
		{"text engines say nothing", []backendView{modView(StateHealthy, ""), modView(StateHealthy, "")}, ""},
		{"they disagree", []backendView{modView(StateHealthy, meshapi.ModalityDecision), modView(StateHealthy, "")}, ""},
	}
	for _, c := range cases {
		if got := modelModality(c.views); got != c.want {
			t.Errorf("%s: modelModality = %q, want %q", c.name, got, c.want)
		}
	}
}

// The value is there from the launch, before the first probe has called the
// backend healthy: a question that arrives while a 9.7 GB checkpoint is still
// loading must queue, not be told the model is text.
func TestBackendModalityIsSetAtLaunch(t *testing.T) {
	b := launched(t, decisionModel("dec-launch"), testDeps(&syncBuffer{}))
	v := b.view(time.Now(), time.Minute)
	if v.State == StateHealthy {
		t.Skip("the backend raced to healthy; the launch-time claim is still made by views below")
	}
	if v.Modality != meshapi.ModalityDecision {
		t.Errorf("view at launch (state %v): modality = %q, want decision", v.State, v.Modality)
	}

	c := launched(t, fakeModel("txt-launch", []int{0}), testDeps(&syncBuffer{}))
	if v := c.view(time.Now(), time.Minute); v.Modality != "" {
		t.Errorf("fake engine: modality = %q, want empty (text)", v.Modality)
	}
}

// Supervisor.Modality answers for a model whose backends never reached
// healthy, and the published status and capacity rows carry it: a cold
// start must never show a decision model as text.
func TestSupervisorModalityBeforeHealthy(t *testing.T) {
	s, _ := newTestSupervisor(t)
	dec := decisionModel("dec-sup")
	mustApply(t, s, dec, fakeModel("txt-sup", []int{1}))

	deadline := time.Now().Add(5 * time.Second)
	for s.Modality("dec-sup") != meshapi.ModalityDecision {
		if time.Now().After(deadline) {
			t.Fatalf("Modality(dec-sup) = %q, want decision", s.Modality("dec-sup"))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := s.Modality("txt-sup"); got != "" {
		t.Errorf("Modality(txt-sup) = %q, want empty", got)
	}
	if got := s.Modality("nope"); got != "" {
		t.Errorf("unknown model: %q", got)
	}

	m := mustModel(t, s, "dec-sup")
	if got := modelCapacity(dec, s.views(m)).Modality; got != meshapi.ModalityDecision {
		t.Errorf("capacity row: modality = %q", got)
	}
	if got := modelStatus(dec, s.views(m)).Modality; got != meshapi.ModalityDecision {
		t.Errorf("status row: modality = %q", got)
	}
}

func mustModel(t *testing.T, s *Supervisor, name string) *Model {
	t.Helper()
	m, ok := s.Model(name)
	if !ok {
		t.Fatalf("model %s not present", name)
	}
	return m
}
