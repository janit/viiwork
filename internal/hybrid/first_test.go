package hybrid

import (
	"context"
	"strings"
	"testing"
)

const firstRules = `
steps:
  - name: gate
    model: judge
    systemone: true
    question: "hard?"
    criteria: {"true": "hard", "false": "not hard"}
    input: '{{ .First }}'
    max_input_chars: 300
  - name: route
    model: big
    passthrough: true
`

func TestGateReadsFirstMessage(t *testing.T) {
	rules := mustRules(t, firstRules, "hybrid")
	f := newFake()
	f.results["judge"] = callerResult{P: 0.9}
	first := "Redesign the scheduler across the whole backend."
	if _, err := Run(context.Background(), rules, f, "hybrid", "[tool result: Bash]\nok", WithFirst(first)); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0].Input != first {
		t.Fatalf("gate got %+v, want the first message", f.calls)
	}
}

func TestFirstDefaultsToInput(t *testing.T) {
	rules := mustRules(t, firstRules, "hybrid")
	f := newFake()
	f.results["judge"] = callerResult{P: 0.9}
	if _, err := Run(context.Background(), rules, f, "hybrid", "only message"); err != nil {
		t.Fatal(err)
	}
	if f.calls[0].Input != "only message" {
		t.Fatalf("gate got %q, want the input when no first is given", f.calls[0].Input)
	}
}

func TestInputTemplateIsClipped(t *testing.T) {
	rules := mustRules(t, firstRules, "hybrid")
	f := newFake()
	f.results["judge"] = callerResult{P: 0.9}
	first := strings.Repeat("x", 5000) + " the ask"
	if _, err := Run(context.Background(), rules, f, "hybrid", "tool output", WithFirst(first)); err != nil {
		t.Fatal(err)
	}
	if in := f.calls[0].Input; len(in) > 400 || !strings.HasSuffix(in, "the ask") {
		t.Fatalf("rendered input not clipped to the cap: %d chars", len(in))
	}
}
