package hybrid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const choiceRules = `
steps:
  - name: gate-effort
    model: clef
    systemone: true
    question: "How much effort?"
    choices:
      easy: "routine"
      medium: "ordinary"
      hard: "deep"
  - name: route-hard
    model: coder-hard
    passthrough: true
    when: '{{ eq (index .Steps "gate-effort" "choice") "hard" }}'
  - name: route-easy
    model: coder-easy
    passthrough: true
    when: '{{ and (eq (index .Steps "gate-effort" "choice") "easy") (ge (index .Steps "gate-effort" "probabilities" "easy") 0.5) }}'
  - name: route-medium
    model: coder-medium
    passthrough: true
`

func TestParseChoices(t *testing.T) {
	r, err := Parse([]byte(choiceRules), "manager")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Steps[0].Choices; len(got) != 3 || got["hard"] != "deep" {
		t.Errorf("choices = %v", got)
	}
}

func TestParseChoicesErrors(t *testing.T) {
	base := func(extra string) string {
		return "steps:\n  - name: g\n    model: clef\n" + extra + "  - name: r\n    model: m\n    passthrough: true\n"
	}
	cases := []struct{ name, doc, want string }{
		{"criteria and choices", base("    systemone: true\n    question: q\n    criteria: {\"true\": y, \"false\": n}\n    choices: {a: x, b: y}\n"), "not both"},
		{"one choice", base("    systemone: true\n    question: q\n    choices: {a: x}\n"), "at least two labels"},
		{"label with space", base("    systemone: true\n    question: q\n    choices: {\"a b\": x, c: y}\n"), "no whitespace"},
		{"empty meaning", base("    systemone: true\n    question: q\n    choices: {a: \"\", b: y}\n"), "steps[0].choices.a"},
		{"threshold", base("    systemone: true\n    question: q\n    threshold: 0.6\n    choices: {a: x, b: y}\n"), "steps[0].threshold"},
		{"chat step", base("    prompt: p\n    choices: {a: x, b: y}\n"), "only to a systemone step"},
		{"no question", base("    systemone: true\n    choices: {a: x, b: y}\n"), "needs question"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.doc), "manager")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

// choiceCaller answers every decision call with one scripted choice.
type choiceCaller struct {
	got  CallRequest
	pick string
	prob map[string]float64
}

func (c *choiceCaller) Call(_ context.Context, req CallRequest) (CallResult, error) {
	c.got = req
	return CallResult{Choice: c.pick, Probabilities: c.prob, Confidence: 0.4}, nil
}

func (c *choiceCaller) Stream(ctx context.Context, req CallRequest, _ func([]byte)) (string, error) {
	r, err := c.Call(ctx, req)
	return r.Text, err
}

func TestRunRoutesOnChoice(t *testing.T) {
	rules, err := Parse([]byte(choiceRules), "manager")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pick string
		prob map[string]float64
		want string
	}{
		{"hard", map[string]float64{"easy": 0.1, "medium": 0.3, "hard": 0.6}, "route-hard"},
		{"easy", map[string]float64{"easy": 0.7, "medium": 0.2, "hard": 0.1}, "route-easy"},
		// Picked easy but unsure: the when's probability floor sends it on.
		{"easy", map[string]float64{"easy": 0.4, "medium": 0.35, "hard": 0.25}, "route-medium"},
		{"medium", map[string]float64{"easy": 0.2, "medium": 0.5, "hard": 0.3}, "route-medium"},
	} {
		caller := &choiceCaller{pick: c.pick, prob: c.prob}
		res, err := Run(context.Background(), rules, caller, "manager", "task")
		if err != nil {
			t.Fatal(err)
		}
		if res.Passthrough == nil || res.Passthrough.Name != c.want {
			t.Errorf("%s %v: ended on %v, want %s", c.pick, c.prob, res.Passthrough, c.want)
		}
		if len(caller.got.Choices) != 3 || len(caller.got.Criteria) != 0 {
			t.Errorf("request = %+v", caller.got)
		}
		g := res.Steps["gate-effort"]
		if g["choice"] != c.pick || g["p"] != c.prob[c.pick] || g["confidence"] != 0.4 {
			t.Errorf("result = %v", g)
		}
		if _, ok := g["verdict"]; ok {
			t.Errorf("a choice result has no verdict: %v", g)
		}
	}
}

func TestHTTPCallerChoice(t *testing.T) {
	var gotBody map[string]any
	answer := `{"answers":{"q":{"type":"choice","choice":"hard","probabilities":{"easy":0.1,"medium":0.3,"hard":0.6},"confidence":0.45}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := NewHTTPCaller(srv.URL, nil)
	choices := map[string]string{"easy": "e", "medium": "m", "hard": "h"}
	out, err := c.Call(context.Background(), CallRequest{SystemOne: true, Model: "clef", Input: "s", Question: "q", Choices: choices})
	if err != nil {
		t.Fatal(err)
	}
	if out.Choice != "hard" || out.Probabilities["hard"] != 0.6 || out.Confidence != 0.45 {
		t.Errorf("out = %+v", out)
	}
	q := gotBody["questions"].(map[string]any)["q"].(map[string]any)
	if q["type"] != "choice" || q["instructions"] != "q" || len(q["criteria"].(map[string]any)) != 3 {
		t.Errorf("question = %v", q)
	}

	// A label that was not offered is an error, never a route.
	answer = `{"answers":{"q":{"type":"choice","choice":"extreme","probabilities":{},"confidence":0.9}}}`
	if _, err := c.Call(context.Background(), CallRequest{SystemOne: true, Model: "clef", Input: "s", Question: "q", Choices: choices}); err == nil || !strings.Contains(err.Error(), "not one of the choices") {
		t.Errorf("err = %v", err)
	}
	answer = `{"answers":{}}`
	if _, err := c.Call(context.Background(), CallRequest{SystemOne: true, Model: "clef", Input: "s", Question: "q", Choices: choices}); err == nil {
		t.Error("a missing answer must be an error")
	}
}
