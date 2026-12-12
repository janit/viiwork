package hybrid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"
)

// Result is what a run produces.
type Result struct {
	// Answer is the terminal reply: the last answer step's rendered text,
	// or the last call step's text when the rules end on a call.
	Answer string
	// AnswerFromAnswerStep reports whether an answer step produced the
	// Answer: false when the walk ended on a call and the answer is that
	// call's text. The backend's stream path needs the difference — a
	// streamed leg's chunks already reached the client, so its text must
	// not be sent again as the closing chunk.
	AnswerFromAnswerStep bool
	// Steps is every step result collected so far, by step name.
	Steps map[string]map[string]any
	// Errors annotates steps that were skipped or degraded (a when that
	// would not render); it never fails the run by itself.
	Errors []string
	// Timings records each step's wall-clock duration.
	Timings []StepTiming
	// Passthrough is the passthrough step the walk ended on, nil when it
	// ended otherwise. The run does not call its model: the backend forwards
	// the client's own request there and relays the reply.
	Passthrough *Step
}

// StepTiming records one step's duration.
type StepTiming struct {
	Name     string
	Duration time.Duration
}

// StepResult is one step's contribution to .Steps. A systemone step carries
// P and Verdict, or for a choices step Choice, Probabilities, Confidence and
// P (the chosen label's probability); a chat step carries Text, and JSON
// when json_output parsed.
//
// The fields carry yaml tags so a template can index them as maps: the
// frozen template shape is {{ index .Steps "gate" "p" }}, which needs the
// result to BE a map when text/template reads it.
type StepResult struct {
	Text    string         `yaml:"text"`
	P       float64        `yaml:"p"`
	Verdict bool           `yaml:"verdict"`
	JSON    map[string]any `yaml:"json,omitempty"`
	// Choice is the label a choices step picked; empty for any other step.
	Choice        string             `yaml:"choice,omitempty"`
	Probabilities map[string]float64 `yaml:"probabilities,omitempty"`
	Confidence    float64            `yaml:"confidence,omitempty"`
}

// Map is the map view of a step result, the shape .Steps holds for the
// templates.
func (r StepResult) Map() map[string]any {
	if r.Choice != "" {
		// No verdict: a choice is not a yes/no, and a when that reads one
		// gets nil, which no comparison accepts, rather than a false that
		// would pass for an answer.
		return map[string]any{
			"text": r.Text, "p": r.P, "choice": r.Choice,
			"probabilities": r.Probabilities, "confidence": r.Confidence,
		}
	}
	m := map[string]any{"text": r.Text, "p": r.P, "verdict": r.Verdict}
	if r.JSON != nil {
		m["json"] = r.JSON
	}
	return m
}

// CallRequest is one leg's call, as the program sees it.
type CallRequest struct {
	SystemOne bool
	Model     string
	Input     string
	Question  string
	Criteria  map[string]string
	// Choices, when set, asks a choice question in place of Criteria's
	// yes/no.
	Choices map[string]string
	Prompt  string
	// Temperature is the chat step's, passed through.
	Temperature float64
}

// CallResult is one leg's answer.
type CallResult struct {
	Text string
	P    float64
	// Choice, Probabilities and Confidence answer a choice question.
	Choice        string
	Probabilities map[string]float64
	Confidence    float64
}

// Caller is the seam between the program and the mesh: one method per leg,
// both bounded by the context the walker gives them.
type Caller interface {
	Call(ctx context.Context, req CallRequest) (CallResult, error)
	// Stream is the streaming variant: it tees the reply's chunks to the
	// writer as they arrive and returns the whole text.
	Stream(ctx context.Context, req CallRequest, sink func(chunk []byte)) (string, error)
}

// Run walks the rules over the input. Self is the hybrid model's own name:
// a step calling it is refused here too, not only at load (the loop guard —
// the rules could have been hand-built or the name changed between load and
// run). The walk is ordered; when false skips a step; a call step failing
// without on_error aborts the run; on_timeout and on_error jump to a later
// step; an answer step ends the run.
func Run(ctx context.Context, rules *Rules, caller Caller, self, input string, opts ...RunOption) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := runConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	for _, s := range rules.Steps {
		if s.IsCall() && s.Model == self {
			return Result{}, fmt.Errorf("step %q: model %q is the hybrid model itself: a step may not call the program that runs it", s.Name, self)
		}
	}
	first := cfg.first
	if first == "" {
		first = input
	}
	data := templateData{Input: input, First: first, Steps: map[string]map[string]any{}}
	res := Result{Steps: data.Steps}

	// The walk: i is the next step, jump overrides it. lastCall is the most
	// recent completed call's text: the answer when no answer step ran.
	var lastCall string
	for i := 0; i < len(rules.Steps); {
		s := &rules.Steps[i]
		if s.When != "" {
			wt, err := parseWhen(s.When)
			if err != nil {
				// Unparseable when: validation refuses it, so this is a
				// hand-built Rules — skip and annotate.
				res.Errors = append(res.Errors, fmt.Sprintf("when:%s: %v", s.Name, err))
				i++
				continue
			}
			ok, err := wt.render(data)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("when:%s: %v", s.Name, err))
				i++
				continue
			}
			if !ok {
				i++
				continue
			}
		}
		if s.Answer != "" {
			tmpl, err := template.New("answer").Funcs(templateFuncs).Parse(s.Answer)
			if err != nil {
				return Result{}, fmt.Errorf("steps: answer %q: %w", s.Name, err)
			}
			var sb strings.Builder
			if err := tmpl.Execute(&sb, data); err != nil {
				return Result{}, fmt.Errorf("steps: answer %q: %w", s.Name, err)
			}
			res.Answer = sb.String()
			res.AnswerFromAnswerStep = true
			return res, nil
		}
		if s.Passthrough {
			res.Passthrough = s
			return res, nil
		}
		// A call step.
		start := time.Now()
		out, err := callStep(ctx, caller, s, data, cfg)
		res.Timings = append(res.Timings, StepTiming{Name: s.Name, Duration: time.Since(start)})
		if err != nil {
			jump := s.OnError
			if isTimeout(err) {
				jump = s.OnTimeout
			}
			if jump == "" {
				return Result{}, fmt.Errorf("step %q: %w", s.Name, err)
			}
			j, ok := stepIndex(rules, jump)
			if !ok {
				return Result{}, fmt.Errorf("step %q: %s names no step %q", s.Name, "on_error", jump)
			}
			i = j
			continue
		}
		data.Steps[s.Name] = out.Map()
		lastCall = out.Text
		i++
	}
	// The list ended without an answer step: the last completed call's text
	// is the answer (the plan's manager rules always end on one, but a
	// rules file of call steps only must still answer like a model).
	res.Answer = lastCall
	return res, nil
}

// runConfig carries the backend's streaming wish: when a sink is set, the
// step named by StreamStep streams its reply through it (the judge leg of a
// stream:true request — the client sees the generating model's chunks as
// they arrive).
type runConfig struct {
	first      string
	streamStep string
	sink       func(chunk []byte)
}

// RunOption tunes a run.
type RunOption func(*runConfig)

// WithStreamStep names the step whose reply streams through sink: the
// backend sets it to the last chat call step when the client asked for
// stream:true, and passes a sink that writes SSE chunks to the client.
// WithFirst gives the run the conversation's first user message, which
// templates read as .First.
func WithFirst(first string) RunOption {
	return func(c *runConfig) { c.first = first }
}

func WithStreamStep(step string, sink func(chunk []byte)) RunOption {
	return func(c *runConfig) { c.streamStep, c.sink = step, sink }
}

func callStep(ctx context.Context, caller Caller, s *Step, data templateData, cfg runConfig) (StepResult, error) {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	prompt := s.Prompt
	if !s.SystemOne && s.Prompt != "" {
		tmpl, err := template.New("prompt").Funcs(templateFuncs).Parse(s.Prompt)
		if err != nil {
			return StepResult{}, fmt.Errorf("step %q: prompt: %w", s.Name, err)
		}
		var sb strings.Builder
		if err := tmpl.Execute(&sb, data); err != nil {
			return StepResult{}, fmt.Errorf("step %q: prompt: %w", s.Name, err)
		}
		prompt = sb.String()
	}
	input := data.Input
	if s.Input != "" {
		tmpl, err := template.New("input").Funcs(templateFuncs).Parse(s.Input)
		if err != nil {
			return StepResult{}, fmt.Errorf("step %q: input: %w", s.Name, err)
		}
		var sb strings.Builder
		if err := tmpl.Execute(&sb, data); err != nil {
			return StepResult{}, fmt.Errorf("step %q: input: %w", s.Name, err)
		}
		input = sb.String()
	}
	req := CallRequest{
		SystemOne: s.SystemOne, Model: s.Model, Input: clipInput(input, s.MaxInputChars),
		Question: s.Question, Criteria: s.Criteria, Choices: s.Choices, Prompt: prompt,
		Temperature: s.Temperature,
	}
	var (
		out CallResult
		err error
	)
	if cfg.streamStep == s.Name && cfg.sink != nil {
		out.Text, err = caller.Stream(cctx, req, cfg.sink)
	} else {
		out, err = caller.Call(cctx, req)
	}
	if err != nil {
		return StepResult{}, err
	}
	if s.SystemOne && len(s.Choices) > 0 {
		return StepResult{
			P: out.Probabilities[out.Choice], Choice: out.Choice,
			Probabilities: out.Probabilities, Confidence: out.Confidence,
		}, nil
	}
	if s.SystemOne {
		threshold := s.Threshold
		if threshold <= 0 {
			threshold = DefaultThreshold
		}
		return StepResult{P: out.P, Verdict: out.P >= threshold}, nil
	}
	r := StepResult{Text: out.Text}
	if s.JSONOutput {
		if err := json.Unmarshal([]byte(out.Text), &r.JSON); err != nil {
			return StepResult{}, fmt.Errorf("step %q: json_output: %w", s.Name, err)
		}
	}
	return r, nil
}

type templateData struct {
	Input string
	// First is the conversation's first user message (the last one when the
	// caller does not say, as on a single-message request).
	First string
	Steps map[string]map[string]any
}

func stepIndex(rules *Rules, name string) (int, bool) {
	for i, s := range rules.Steps {
		if s.Name == name {
			return i, true
		}
	}
	return 0, false
}

func stepIndexOfTiming(rules *Rules, name string) int {
	i, _ := stepIndex(rules, name)
	return i
}

func isTimeout(err error) bool {
	return errorsIs(err, context.DeadlineExceeded)
}

// errorsIs is errors.Is, kept as a one-line seam so the timeout check reads
// as the walker's own vocabulary.
func errorsIs(err, target error) bool { return errors.Is(err, target) }

// clipInput keeps an input within max characters (runes, so a multi-byte
// character is never split): the first quarter and the last three quarters
// of the budget, joined by a marker that says how much was left out. The
// end gets more because a long turn is usually pasted material followed by
// the ask. A max of 0, or an input within it, is returned as it is.
func clipInput(input string, max int) string {
	if max <= 0 {
		return input
	}
	r := []rune(input)
	if len(r) <= max {
		return input
	}
	head := max / 4
	tail := max - head
	return string(r[:head]) + fmt.Sprintf("\n[... %d characters left out ...]\n", len(r)-head-tail) + string(r[len(r)-tail:])
}
