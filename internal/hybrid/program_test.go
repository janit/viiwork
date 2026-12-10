package hybrid

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCaller records the calls it received and answers from a script.
type fakeCaller struct {
	mu      sync.Mutex
	calls   []fakeCall
	results map[string]callerResult // by model
	delays  map[string]time.Duration
	errs    map[string]error
}

type fakeCall struct {
	SystemOne bool
	Model     string
	Input     string
	Question  string
	Prompt    string
}

type callerResult struct {
	Text string
	P    float64
	Err  error
}

func newFake() *fakeCaller {
	return &fakeCaller{results: map[string]callerResult{}, delays: map[string]time.Duration{}, errs: map[string]error{}}
}

func (f *fakeCaller) Call(ctx context.Context, req CallRequest) (CallResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{SystemOne: req.SystemOne, Model: req.Model, Input: req.Input, Question: req.Question, Prompt: req.Prompt})
	f.mu.Unlock()
	select {
	case <-ctx.Done():
		return CallResult{}, ctx.Err()
	case <-time.After(f.delays[req.Model]):
	}
	if err := f.errs[req.Model]; err != nil {
		return CallResult{}, err
	}
	r := f.results[req.Model]
	if r.Err != nil {
		return CallResult{}, r.Err
	}
	return CallResult{Text: r.Text, P: r.P}, nil
}

func (f *fakeCaller) Stream(ctx context.Context, req CallRequest, sink func(chunk []byte)) (string, error) {
	res, err := f.Call(ctx, req)
	if err == nil && sink != nil {
		sink([]byte(res.Text))
	}
	return res.Text, err
}

func (f *fakeCaller) count(model string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Model == model {
			n++
		}
	}
	return n
}

const managerYAML = `
steps:
  - name: gate
    model: gate-model
    systemone: true
    question: "Is this real drift?"
    criteria: {"true": "real", "false": "alarm"}
    timeout: 5s
  - name: judge
    model: judge-model
    when: '{{ ge (index .Steps "gate" "p") 0.5 }}'
    prompt: 'judge: {{ .Input }}'
    timeout: 5s
    on_timeout: gate-answer
    on_error: gate-answer
  - name: gate-answer
    answer: 'drift: {{ if ge (index .Steps "gate" "p") 0.5 }}true{{ else }}false{{ end }} (p={{ index .Steps "gate" "p" }})'
`

func mustRules(t *testing.T, body, self string) *Rules {
	t.Helper()
	r, err := Parse([]byte(body), self)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return r
}

func TestRunJudgeBranch(t *testing.T) {
	f := newFake()
	f.results["gate-model"] = callerResult{P: 0.93}
	f.results["judge-model"] = callerResult{Text: "the judge says drift"}
	r := mustRules(t, managerYAML, "manager")
	// The judge leg streams (the backend's stream:true shape): its text is
	// the reply, not a gate-answer that follows it.
	res, err := Run(context.Background(), r, f, "hybrid", "the evidence",
		WithStreamStep("judge", func([]byte) {}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The judge ran and produced text; the walk continued to gate-answer,
	// which is the plan's shape — the answer is the gate-answer template.
	if f.count("judge-model") != 1 {
		t.Errorf("judge called %d times", f.count("judge-model"))
	}
	if !strings.Contains(res.Answer, "drift: true") {
		t.Errorf("answer = %q, want the gate-answer template over p=0.93", res.Answer)
	}
	if f.count("judge-model") != 1 {
		t.Errorf("judge called %d times", f.count("judge-model"))
	}
}

func TestRunGateOnlyBranch(t *testing.T) {
	f := newFake()
	f.results["gate-model"] = callerResult{P: 0.1}
	r := mustRules(t, managerYAML, "manager")
	res, err := Run(context.Background(), r, f, "hybrid", "the evidence")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Answer, "drift: false") {
		t.Errorf("answer = %q", res.Answer)
	}
	if f.count("judge-model") != 0 {
		t.Error("judge was called although when said false")
	}
}

func TestRunJudgeTimeoutFallsToGateAnswer(t *testing.T) {
	f := newFake()
	f.results["gate-model"] = callerResult{P: 0.9}
	f.delays["judge-model"] = 200 * time.Millisecond
	// The judge's own timeout is 5s in the YAML; shorten it by editing the
	// parsed rules directly would test less — instead give the step a tiny
	// timeout through a second parse.
	r := mustRules(t, strings.Replace(managerYAML, "timeout: 5s\n    on_timeout", "timeout: 20ms\n    on_timeout", 1), "manager")
	res, err := Run(context.Background(), r, f, "hybrid", "evidence")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Answer, "gate only") && !strings.Contains(res.Answer, "drift: true") {
		t.Errorf("answer = %q, want the gate-answer step's", res.Answer)
	}
}

func TestRunJudgeErrorJumps(t *testing.T) {
	f := newFake()
	f.results["gate-model"] = callerResult{P: 0.9}
	f.errs["judge-model"] = errors.New("judge is down")
	r := mustRules(t, managerYAML, "manager")
	res, err := Run(context.Background(), r, f, "hybrid", "evidence")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Answer, "drift: true") {
		t.Errorf("answer = %q", res.Answer)
	}
}

func TestRunGateDownAborts(t *testing.T) {
	f := newFake()
	f.errs["gate-model"] = errors.New("gate is down")
	r := mustRules(t, managerYAML, "manager")
	if _, err := Run(context.Background(), r, f, "hybrid", "evidence"); err == nil {
		t.Fatal("Run succeeded with the gate down and no on_error")
	}
}

func TestRunWhenRenderErrorSkipsStep(t *testing.T) {
	body := `
steps:
  - name: a
    model: m1
    prompt: 'p'
  - name: b
    model: m2
    when: '{{ index .Steps "nowhere" "x" }}'
    prompt: 'p'
  - name: c
    answer: 'done'
`
	f := newFake()
	f.results["m1"] = callerResult{Text: "one"}
	r := mustRules(t, body, "hybrid")
	res, err := Run(context.Background(), r, f, "hybrid", "in")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if f.count("m2") != 0 {
		t.Error("b was called although its when failed to render")
	}
	if res.Answer != "done" {
		t.Errorf("answer = %q", res.Answer)
	}
	if len(res.Errors) == 0 || !strings.Contains(res.Errors[0], "b") {
		t.Errorf("errors = %v, want one naming step b", res.Errors)
	}
}

func TestRunAnswerOnlyRules(t *testing.T) {
	r := mustRules(t, "steps:\n  - name: a\n    answer: 'hello {{ .Input }}'\n", "hybrid")
	f := newFake()
	res, err := Run(context.Background(), r, f, "hybrid", "world")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Answer != "hello world" {
		t.Errorf("answer = %q", res.Answer)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v, want none", f.calls)
	}
}

func TestRunSystemOneVerdict(t *testing.T) {
	body := `
steps:
  - name: gate
    model: g
    systemone: true
    question: q
    criteria: {"true": "y", "false": "n"}
    threshold: 0.8
  - name: out
    answer: '{{ if (index .Steps "gate" "verdict") }}high{{ else }}low{{ end }} p={{ index .Steps "gate" "p" }}'
`
	for _, tc := range []struct {
		p    float64
		want string
	}{{0.9, "high"}, {0.5, "low"}} {
		f := newFake()
		f.results["g"] = callerResult{P: tc.p}
		r := mustRules(t, body, "hybrid")
		res, err := Run(context.Background(), r, f, "hybrid", "in")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !strings.HasPrefix(res.Answer, tc.want) {
			t.Errorf("p=%v answer = %q, want prefix %q", tc.p, res.Answer, tc.want)
		}
	}
}

func TestRunChatStepJSONOutput(t *testing.T) {
	body := `
steps:
  - name: a
    model: m
    prompt: 'p'
    json_output: true
  - name: out
    answer: '{{ (index .Steps "a" "json").verdict }}'
`
	f := newFake()
	f.results["m"] = callerResult{Text: `{"verdict": "ok"}`}
	r := mustRules(t, body, "hybrid")
	res, err := Run(context.Background(), r, f, "hybrid", "in")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Answer != "ok" {
		t.Errorf("answer = %q, want ok", res.Answer)
	}
}

func TestRunChatStepBadJSONIsError(t *testing.T) {
	body := `
steps:
  - name: a
    model: m
    prompt: 'p'
    json_output: true
  - name: out
    answer: 'x'
`
	f := newFake()
	f.results["m"] = callerResult{Text: "not json"}
	r := mustRules(t, body, "hybrid")
	if _, err := Run(context.Background(), r, f, "hybrid", "in"); err == nil {
		t.Fatal("Run succeeded with unparseable json_output")
	}
}

func TestRunLoopGuardAtRuntime(t *testing.T) {
	// Parse refuses self; Run must refuse too (the rules could have been
	// built by hand or the name changed between load and run).
	r := &Rules{Steps: []Step{{Name: "a", Model: "manager", Prompt: "p"}}}
	f := newFake()
	if _, err := Run(context.Background(), r, f, "manager", "in"); err == nil || !strings.Contains(err.Error(), "manager") {
		t.Errorf("Run err = %v, want one naming the self model", err)
	}
}

func TestRunStepsMapVisible(t *testing.T) {
	body := `
steps:
  - name: a
    model: m
    prompt: 'p'
  - name: out
    answer: '{{ len .Steps }} {{ index .Steps "a" "text" }}'
`
	f := newFake()
	f.results["m"] = callerResult{Text: "the text"}
	r := mustRules(t, body, "hybrid")
	res, err := Run(context.Background(), r, f, "hybrid", "in")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Answer != "1 the text" {
		t.Errorf("answer = %q", res.Answer)
	}
}

func TestRunPassesQuestionAndPrompt(t *testing.T) {
	f := newFake()
	f.results["g"] = callerResult{P: 0.1}
	f.results["c"] = callerResult{Text: "x"}
	r := mustRules(t, `
steps:
  - name: gate
    model: g
    systemone: true
    question: "is it drift"
    criteria: {"true": "y", "false": "n"}
  - name: chat
    model: c
    prompt: 'judge {{ .Input }}'
  - name: out
    answer: done
`, "hybrid")
	if _, err := Run(context.Background(), r, f, "hybrid", "the evidence"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var gate, chat fakeCall
	for _, c := range f.calls {
		if c.SystemOne {
			gate = c
		} else {
			chat = c
		}
	}
	if gate.Question != "is it drift" || gate.Model != "g" {
		t.Errorf("gate call = %+v", gate)
	}
	if chat.Prompt != "judge the evidence" {
		t.Errorf("chat prompt = %q", chat.Prompt)
	}
}

var _ = fmt.Sprintf

// Fix-pass finding 1: a program that ends on a call step (no answer step
// ran) must not report an answer that came from an answer step — the
// backend's stream path appends the answer as a closing chunk, and the
// streamed leg's text IS that answer, so doubling it would show the client
// the generating model's reply twice.
func TestRunCallEndingReportsNoAnswerStep(t *testing.T) {
	f := newFake()
	f.results["chat-model"] = callerResult{Text: "the whole reply"}
	r := mustRules(t, `
steps:
  - name: only
    model: chat-model
    prompt: 'answer: {{ .Input }}'
`, "manager")
	var streamed []byte
	res, err := Run(context.Background(), r, f, "hybrid", "x",
		WithStreamStep("only", func(b []byte) { streamed = append(streamed, b...) }))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.AnswerFromAnswerStep {
		t.Error("AnswerFromAnswerStep = true, but the walk ended on a call step")
	}
	if res.Answer != "the whole reply" {
		t.Errorf("answer = %q, want the last call's text", res.Answer)
	}
	if string(streamed) != "the whole reply" {
		t.Errorf("streamed = %q", streamed)
	}
}

func TestRunAnswerStepReportsAnswerStep(t *testing.T) {
	f := newFake()
	f.results["gate-model"] = callerResult{P: 0.1}
	r := mustRules(t, managerYAML, "manager")
	res, err := Run(context.Background(), r, f, "hybrid", "x")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.AnswerFromAnswerStep {
		t.Error("AnswerFromAnswerStep = false, but gate-answer answered")
	}
}

// Fix-pass finding 2: a rules file whose every step can be skipped has no
// terminal path and answers an empty 200 forever. Validation must refuse
// it: at least one answer step, or at least one step that carries no when.
func TestParseRefusesAllSkippable(t *testing.T) {
	_, err := Parse([]byte(`
steps:
  - name: a
    model: m1
    prompt: 'a'
    when: 'false'
  - name: b
    model: m2
    prompt: 'b'
    when: 'false'
`), "manager")
	if err == nil {
		t.Fatal("Parse accepted a rules file with no terminal path")
	}
	if !strings.Contains(err.Error(), "terminal") {
		t.Errorf("error = %v, want it to name the terminal path", err)
	}
}
