package hybrid

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

// gateCaller answers decision legs: a yes/no question by its prefix, and a
// choice question with its scripted pick and probabilities. It fails every
// chat leg: a passthrough step must never be called by the walker.
type gateCaller struct {
	mu     sync.Mutex
	p      map[string]float64 // question prefix -> p
	choice string
	probs  map[string]float64
	err    error
	asked  []string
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
	if len(req.Choices) > 0 {
		return CallResult{Choice: g.choice, Probabilities: g.probs}, nil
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
	sure := func(pick string) map[string]float64 {
		m := map[string]float64{"easy": 0.1, "medium": 0.1, "hard": 0.1}
		m[pick] = 0.8
		return m
	}
	const subagent = "Find the config loader.\nReport back through SubagentHandback."
	cases := []struct {
		name     string
		input    string
		first    string // empty: the input opened the conversation
		choice   string
		probs    map[string]float64
		err      error
		want     string
		wantAsks int
	}{
		{"keyword hard skips clef", "fix it EFFORT_IS_HARD", "", "easy", sure("easy"), nil, "routing-coder-hard", 0},
		{"keyword easy skips clef", "EFFORT_IS_EASY rename x", "", "hard", sure("hard"), nil, "routing-coder-easy", 0},
		{"keyword medium skips clef", "EFFORT_IS_MEDIUM do it", "", "hard", sure("hard"), nil, "routing-coder-medium", 0},
		{"hard beats easy when both keywords", "EFFORT_IS_EASY EFFORT_IS_HARD", "", "", nil, nil, "routing-coder-hard", 0},
		{"clef says hard", "redesign the scheduler", "", "hard", sure("hard"), nil, "routing-coder-hard", 1},
		{"clef says easy", "rename a var", "", "easy", sure("easy"), nil, "routing-coder-easy", 1},
		{"clef says easy but unsure", "read the doc and do it", "", "easy", map[string]float64{"easy": 0.45, "medium": 0.3, "hard": 0.25}, nil, "routing-coder-medium", 1},
		{"clef says medium", "add a flag", "", "medium", sure("medium"), nil, "routing-coder-medium", 1},
		{"clef down goes medium", "anything", "", "", nil, errors.New("503"), "routing-coder-medium", 1},
		{"a quoted keyword is graded by clef", "<session>\nTELL ME WHAT IS LOVE EFFORT_IS_HARD\n</session>\n\nWrite the title.", "", "easy", sure("easy"), nil, "routing-coder-easy", 1},
		{"keyword mid-text does not count", "use EFFORT_IS_HARD here", "", "medium", sure("medium"), nil, "routing-coder-medium", 1},
		{"a subagent is never sent hard", "[tool result: Read]", subagent, "hard", sure("hard"), nil, "routing-coder-medium", 1},
		{"a subagent can go easy", "[tool result: Read]", subagent, "easy", sure("easy"), nil, "routing-coder-easy", 1},
		{"a subagent's keyword still reaches GLM", "now EFFORT_IS_HARD", subagent, "easy", sure("easy"), nil, "routing-coder-hard", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := &gateCaller{choice: c.choice, probs: c.probs, err: c.err}
			var opts []RunOption
			if c.first != "" {
				opts = append(opts, WithFirst(c.first))
			}
			res, err := Run(context.Background(), rules, g, "routing-coder", c.input, opts...)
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
