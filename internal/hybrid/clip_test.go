package hybrid

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClipInput(t *testing.T) {
	if got := clipInput("short", 0); got != "short" {
		t.Errorf("max 0: got %q", got)
	}
	if got := clipInput("exactly ten", 11); got != "exactly ten" {
		t.Errorf("within max: got %q", got)
	}
	long := "ASK-AT-START " + strings.Repeat("x", 10000) + " ASK-AT-END"
	got := clipInput(long, 1000)
	if !strings.HasPrefix(got, "ASK-AT-START") || !strings.HasSuffix(got, "ASK-AT-END") {
		t.Errorf("clipped input lost an end: %q...%q", got[:20], got[len(got)-20:])
	}
	left := utf8.RuneCountInString(long) - 1000
	if !strings.Contains(got, "[... "+strconv.Itoa(left)+" characters left out ...]") {
		t.Errorf("no marker for %d left out in %q", left, got[240:300])
	}
	// 250 kept at the start, 750 at the end, plus the marker.
	if n := utf8.RuneCountInString(got); n > 1000+60 {
		t.Errorf("clipped to %d runes, want about 1000", n)
	}
	// Multi-byte characters are counted and cut as characters.
	runes := strings.Repeat("ä", 5000)
	if c := clipInput(runes, 400); !utf8.ValidString(c) {
		t.Error("clipping split a multi-byte character")
	}
}

func TestGateGetsClippedInput(t *testing.T) {
	rules := mustRules(t, `
steps:
  - name: gate
    model: judge
    systemone: true
    question: "hard?"
    criteria: {"true": "hard", "false": "not hard"}
    max_input_chars: 1000
  - name: route
    model: big
    passthrough: true
`, "hybrid")
	f := newFake()
	f.results["judge"] = callerResult{P: 0.9}
	long := strings.Repeat("y", 50000) + " is this hard?"
	res, err := Run(context.Background(), rules, f, "hybrid", long)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passthrough == nil || res.Passthrough.Name != "route" {
		t.Fatalf("want the run to end on route, got %+v", res.Passthrough)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls %d, want 1", len(f.calls))
	}
	in := f.calls[0].Input
	if utf8.RuneCountInString(in) > 1060 || !strings.HasSuffix(in, "is this hard?") {
		t.Errorf("gate got %d runes ending %q, want ~1000 ending with the ask", utf8.RuneCountInString(in), in[len(in)-20:])
	}
}
