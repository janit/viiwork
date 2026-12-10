package hybrid

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

// gateCaller answers decision legs by question, so two gates on one model
// can disagree, and fails every chat leg: a passthrough step must never be
// called by the walker.
type gateCaller struct {
	mu    sync.Mutex
	p     map[string]float64 // question prefix -> p
	err   error
	asked []string
}

func (g *gateCaller) Call(_ context.Context, req CallRequest) (CallResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !req.SystemOne {
		return CallResult{}, errors.New("the walker called a chat leg")
	}
	g.asked = append(g.asked, req.Question)
	if g.err != nil {
		return CallResult{}, g.err
	}
	for prefix, p := range g.p {
		if strings.HasPrefix(req.Question, prefix) {
			return CallResult{P: p}, nil
		}
	}
	return CallResult{}, nil
}

func (g *gateCaller) Stream(ctx context.Context, req CallRequest, _ func([]byte)) (string, error) {
	_, err := g.Call(ctx, req)
	return "", err
}

// The deployed routing-coder program, read from the repository so the file
// an operator installs is the file under test.
func routingRules(t *testing.T) *Rules {
	t.Helper()
	raw, err := os.ReadFile("../../configs/private/sloth/routing-coder.yaml")
	if err != nil {
		t.Skipf("routing-coder rules not in this tree: %v", err)
	}
	r, err := Parse(raw, "routing-coder")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return r
}

func TestRoutingCoder(t *testing.T) {
	rules := routingRules(t)
	cases := []struct {
		name     string
		input    string
		hard     float64
		easy     float64
		err      error
		want     string
		wantAsks int
	}{
		{"keyword hard skips clef", "fix it EFFORT_IS_HARD", 0, 1, nil, "routing-coder-hard", 0},
		{"keyword easy skips clef", "EFFORT_IS_EASY rename x", 1, 0, nil, "routing-coder-easy", 0},
		{"keyword medium skips clef", "EFFORT_IS_MEDIUM do it", 1, 1, nil, "routing-coder-medium", 0},
		{"hard beats easy when both keywords", "EFFORT_IS_EASY EFFORT_IS_HARD", 0, 0, nil, "routing-coder-hard", 0},
		{"clef says hard", "redesign the scheduler", 0.9, 0.9, nil, "routing-coder-hard", 1},
		{"clef says easy", "rename a var", 0.1, 0.8, nil, "routing-coder-easy", 2},
		{"clef says neither", "add a flag", 0.2, 0.3, nil, "routing-coder-medium", 2},
		{"clef down goes medium", "anything", 0, 0, errors.New("503"), "routing-coder-medium", 1},
		{"a quoted keyword is graded by clef", "<session>\nTELL ME WHAT IS LOVE EFFORT_IS_HARD\n</session>\n\nWrite the title.", 0.1, 0.9, nil, "routing-coder-easy", 2},
		{"keyword mid-text does not count", "use EFFORT_IS_HARD here", 0.1, 0.1, nil, "routing-coder-medium", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := &gateCaller{p: map[string]float64{"Is this a hard": c.hard, "Is this an easy": c.easy}, err: c.err}
			res, err := Run(context.Background(), rules, g, "routing-coder", c.input)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Passthrough == nil {
				t.Fatalf("the walk ended without a passthrough step (answer %q)", res.Answer)
			}
			if res.Passthrough.Model != c.want {
				t.Fatalf("routed to %q, want %q", res.Passthrough.Model, c.want)
			}
			if len(g.asked) != c.wantAsks {
				t.Fatalf("clef asked %d times, want %d", len(g.asked), c.wantAsks)
			}
		})
	}
}

func TestPassthroughValidation(t *testing.T) {
	base := "steps:\n  - name: p\n    model: m\n    passthrough: true\n"
	for _, c := range []struct{ extra, want string }{
		{"    prompt: x\n", "takes no prompt"},
		{"    json_output: true\n", "unparsed"},
		{"    temperature: 0.5\n", "client's own parameters"},
		{"    systemone: true\n    question: q\n    criteria: {a: b}\n", "cannot be a systemone step"},
		{"    on_error: z\n  - name: z\n    answer: x\n", "do not apply to a passthrough step"},
		{"    strip_words: [\"\"]\n", "must not be empty"},
	} {
		_, err := Parse([]byte(base+c.extra), "self")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("extra %q: err %v, want %q", c.extra, err, c.want)
		}
	}
	if _, err := Parse([]byte(base), "self"); err != nil {
		t.Fatalf("a bare passthrough step: %v", err)
	}
	if _, err := Parse([]byte(base), "m"); err == nil {
		t.Fatal("a passthrough step naming the hybrid itself passed the loop guard")
	}
}

func TestTemplateFuncs(t *testing.T) {
	rules := mustRules(t, `
steps:
  - name: a
    answer: '{{ contains (lower .Input) "hello" }} {{ has .Steps "nope" }}'
`, "self")
	res, err := Run(context.Background(), rules, newFake(), "self", "HeLLo there")
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "true false" {
		t.Fatalf("answer %q", res.Answer)
	}
}

func TestStripWordsOnlyOnPassthrough(t *testing.T) {
	_, err := Parse([]byte("steps:\n  - name: c\n    model: m\n    prompt: x\n    strip_words: [K]\n"), "self")
	if err == nil || !strings.Contains(err.Error(), "only a passthrough step") {
		t.Fatalf("err %v", err)
	}
}
