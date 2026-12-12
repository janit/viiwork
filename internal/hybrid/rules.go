package hybrid

import (
	"fmt"
	"os"
	"strings"
	"text/template"
	"time"

	"gopkg.in/yaml.v3"
)

// maxRulesSize bounds what is read from models[].path. A real rules file is
// a few kilobytes; the same guard as Strata's config file: a model of many
// gigabytes left in place must not be read into the node to find that out.
const maxRulesSize = 1 << 20

// DefaultTimeout bounds one call step when the rules say nothing.
const DefaultTimeout = 60 * time.Second

// DefaultThreshold is the verdict cut of a systemone step when the rules
// say nothing: verdict = p >= threshold.
const DefaultThreshold = 0.5

// Rules is a parsed and validated rules file.
type Rules struct {
	Steps []Step
	// Sticky, when set, keeps a conversation on the passthrough step its
	// first routed turn took, so the routed model's host can reuse that
	// conversation's KV cache: later turns are forwarded there without
	// running the program, until the entry idles out or Unless renders true.
	Sticky *Sticky
	// FailAfter, when set, is how long a model a step calls may be
	// unavailable (no host serving it, an alias's own target included)
	// before the requests that need it are refused with a 500 naming it,
	// instead of going on through on_error jumps or an alias's fallback
	// unnoticed. 0 never refuses.
	FailAfter time.Duration
}

// Step is one entry of steps[]. A step is either a call step (Model set)
// that reaches a model of the mesh, or an answer step (Answer set) that
// ends the run with a rendered reply.
type Step struct {
	Name  string
	Model string
	// SystemOne selects the decision leg: POST /v1/systemone with
	// Question/Criteria, result {p, verdict}.
	SystemOne bool
	// Question and Criteria are the decision leg's typed question.
	Question string
	Criteria map[string]string
	// Choices, set in place of Criteria, makes the decision a choice among
	// its labels (each mapped to what it means): one call picks one, and
	// the result is {choice, probabilities, confidence, p}, p being the
	// chosen label's probability. Threshold does not apply.
	Choices map[string]string
	// Prompt is the chat leg's prompt template, over .Input and .Steps.
	Prompt string
	// Temperature is passed through on the chat leg.
	Temperature float64
	// JSONOutput parses the chat reply as JSON into the step result.
	JSONOutput bool
	// Threshold is the verdict cut of a systemone step.
	Threshold float64
	// When is a template rendered to a boolean; false skips the step.
	When string
	// Timeout bounds the call; 0 means DefaultTimeout.
	Timeout time.Duration
	// OnTimeout and OnError name a later step to jump to; empty aborts.
	OnTimeout string
	OnError   string
	// Answer is the terminal reply template of an answer step.
	Answer string
	// Passthrough makes a chat call step terminal and transparent: the
	// client's whole request (messages, system prompt, tools, stream) goes
	// to Model with only the model name changed, and the reply is relayed
	// to the client as the model wrote it. The walker does not call it; it
	// ends the run naming the step, and the backend forwards.
	Passthrough bool
	// StripWords are removed from the text of every user message before a
	// passthrough forward: routing keywords are for the router, and a model
	// that sees one may answer about it instead of the question.
	StripWords []string
	// Wait is how long a passthrough step keeps asking while its model is
	// busy: a refusal before the first byte (429/503: every slot full, the
	// node's queue budget spent) is retried until Wait has passed. 0 asks
	// once. A forward already answering is never cut by it.
	Wait time.Duration
	// OnBusy names a later passthrough step that takes the request when the
	// model is still busy after Wait. Empty relays the refusal. The sticky
	// pin stays on this step, so the conversation's next turn asks this
	// step's model first again.
	OnBusy string
	// MaxInputChars caps the input a gate or chat step sends: a longer one
	// keeps its first quarter and last three quarters of the cap, with a
	// marker naming what was left out, so a decision model with a fixed
	// batch still sees the ask (usually at an end) of a long pasted turn.
	// 0 sends it whole.
	MaxInputChars int
	// Input, when set, is a template rendered with the run's data whose
	// result the step sends in place of the last user message: '{{ .First }}'
	// grades a conversation by the message that opened it, so a re-grade
	// (after a pin expired or the backend restarted) does not judge a turn
	// that is only a tool's result. A gate or chat step only; max_input_chars
	// applies to the rendered text.
	Input string
}

// IsCall reports whether the step reaches a model.
func (s Step) IsCall() bool { return s.Model != "" }

// index is the position of every step name.
func (r *Rules) index() map[string]int {
	m := make(map[string]int, len(r.Steps))
	for i, s := range r.Steps {
		m[s.Name] = i
	}
	return m
}

// Load reads and validates a rules file. Every error names the YAML path
// (steps[1].when: ...), the strata discipline: the operator edits the file
// the error points at.
func Load(path string) (*Rules, error) {
	raw, err := readRules(path)
	if err != nil {
		return nil, err
	}
	// Load does not know the model's own name; the engine validates the loop
	// guard with the name it was given (Parse's self), and the backend
	// re-checks at run time.
	return Parse(raw, "")
}

func readRules(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxRulesSize {
		return nil, fmt.Errorf("%s: the rules file must be a regular file of at most %d bytes", path, maxRulesSize)
	}
	return os.ReadFile(path)
}

// rawRules mirrors the file with the node's own type. Values whose type is
// loose (duration, optional number) stay strings or pointers so the error
// can name the key the operator wrote.
type rawRules struct {
	Steps        []rawStep        `yaml:"steps"`
	Sticky       *rawSticky       `yaml:"sticky"`
	Availability *rawAvailability `yaml:"availability"`
}

type rawAvailability struct {
	FailAfter string `yaml:"fail_after"`
}

type rawSticky struct {
	TTL    string `yaml:"ttl"`
	Unless string `yaml:"unless"`
}

// Sticky is the rules file's sticky: block.
type Sticky struct {
	// TTL is how long an idle conversation keeps its step.
	TTL time.Duration
	// Unless is a template over .Input (no .Steps: nothing has run) that,
	// rendered true, runs the program afresh and re-pins the conversation
	// to whatever it picks — an explicit routing keyword, for instance.
	Unless string
}

// DefaultStickyTTL is a sticky block's idle lifetime when it names none.
const DefaultStickyTTL = time.Hour

type rawStep struct {
	Name          string
	Model         string
	SystemOne     bool
	Question      string
	Criteria      map[string]string
	Choices       map[string]string
	Prompt        string
	Temperature   *float64
	JSONOutput    bool `yaml:"json_output"`
	Threshold     *float64
	When          string
	Timeout       string
	OnTimeout     string `yaml:"on_timeout"`
	OnError       string `yaml:"on_error"`
	Answer        string
	Passthrough   bool
	StripWords    []string `yaml:"strip_words"`
	Wait          string
	OnBusy        string `yaml:"on_busy"`
	MaxInputChars int    `yaml:"max_input_chars"`
	Input         string
}

// Parse decodes a rules document strictly and validates it. Self is the
// hybrid model's own name: a step whose model is Self is refused (the loop
// guard, at load).
func Parse(raw []byte, self string) (*Rules, error) {
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	var doc rawRules
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parsing rules: %w", err)
	}
	if len(doc.Steps) == 0 {
		return nil, fmt.Errorf("rules: steps: at least one step is required")
	}
	r := &Rules{Steps: make([]Step, len(doc.Steps))}
	for i, rs := range doc.Steps {
		s := Step{
			Name: rs.Name, Model: rs.Model, SystemOne: rs.SystemOne,
			Question: rs.Question, Criteria: rs.Criteria, Choices: rs.Choices, Prompt: rs.Prompt,
			JSONOutput: rs.JSONOutput, When: rs.When,
			OnTimeout: rs.OnTimeout, OnError: rs.OnError, Answer: rs.Answer,
			Passthrough: rs.Passthrough, StripWords: rs.StripWords,
			OnBusy: rs.OnBusy, MaxInputChars: rs.MaxInputChars, Input: rs.Input,
		}
		if rs.Temperature != nil {
			s.Temperature = *rs.Temperature
		}
		s.Threshold = DefaultThreshold
		if rs.Threshold != nil && len(rs.Choices) > 0 {
			return nil, fmt.Errorf("steps[%d].threshold: a choices step picks a label, it has no verdict to cut (compare its probabilities in a when instead)", i)
		}
		if rs.Threshold != nil {
			s.Threshold = *rs.Threshold
		}
		if rs.Timeout != "" {
			d, err := time.ParseDuration(rs.Timeout)
			if err != nil {
				return nil, fmt.Errorf("steps[%d].timeout %q: %w", i, rs.Timeout, err)
			}
			s.Timeout = d
		}
		if rs.Wait != "" {
			d, err := time.ParseDuration(rs.Wait)
			if err != nil {
				return nil, fmt.Errorf("steps[%d].wait %q: %w", i, rs.Wait, err)
			}
			s.Wait = d
		}
		r.Steps[i] = s
	}
	if doc.Sticky != nil {
		st := &Sticky{TTL: DefaultStickyTTL, Unless: doc.Sticky.Unless}
		if doc.Sticky.TTL != "" {
			d, err := time.ParseDuration(doc.Sticky.TTL)
			if err != nil {
				return nil, fmt.Errorf("sticky.ttl %q: %w", doc.Sticky.TTL, err)
			}
			st.TTL = d
		}
		r.Sticky = st
	}
	if a := doc.Availability; a != nil && a.FailAfter != "" {
		d, err := time.ParseDuration(a.FailAfter)
		if err != nil {
			return nil, fmt.Errorf("availability.fail_after %q: %w", a.FailAfter, err)
		}
		r.FailAfter = d
	}
	if err := r.Validate(self); err != nil {
		return nil, err
	}
	return r, nil
}

// Validate enforces the rules of docs/hybrid.md. Every error names the YAML
// path of the key it refuses.
func (r *Rules) Validate(self string) error {
	if len(r.Steps) == 0 {
		return fmt.Errorf("rules: steps: at least one step is required")
	}
	seen := map[string]int{}
	for i := range r.Steps {
		s := &r.Steps[i]
		p := fmt.Sprintf("steps[%d]", i)
		if s.Name == "" || strings.ContainsAny(s.Name, " \t\n") {
			return fmt.Errorf("%s.name %q must be non-empty and contain no whitespace", p, s.Name)
		}
		if j, dup := seen[s.Name]; dup {
			return fmt.Errorf("%s.name %q is already used by steps[%d]", p, s.Name, j)
		}
		seen[s.Name] = i
		call, answer := s.IsCall(), s.Answer != ""
		switch {
		case call && answer:
			return fmt.Errorf("%s: set model or answer, not both", p)
		case !call && !answer:
			return fmt.Errorf("%s: a step is a call step (model:) or an answer step (answer:), and this is neither", p)
		}
		if call {
			if s.Model == "" {
				return fmt.Errorf("%s.model must not be empty", p)
			}
			if s.Model == self {
				return fmt.Errorf("%s.model %q is the hybrid model itself: a step may not call the program that runs it", p, s.Model)
			}
			if s.Passthrough {
				// The client's request is the prompt, the model's reply is
				// the answer, and once a byte is relayed there is nowhere to
				// jump: everything a chat step shapes is refused here.
				switch {
				case s.SystemOne:
					return fmt.Errorf("%s: a passthrough step forwards a chat request; it cannot be a systemone step", p)
				case s.Prompt != "":
					return fmt.Errorf("%s.prompt: a passthrough step sends the client's own messages; it takes no prompt", p)
				case s.JSONOutput:
					return fmt.Errorf("%s.json_output: a passthrough step's reply goes to the client unparsed", p)
				case s.Temperature != 0:
					return fmt.Errorf("%s.temperature: a passthrough step sends the client's own parameters", p)
				case s.OnTimeout != "" || s.OnError != "":
					return fmt.Errorf("%s: on_timeout and on_error do not apply to a passthrough step (it ends the run; for a fallback model, call an alias with fallbacks)", p)
				}
			} else if s.SystemOne {
				switch {
				case s.Question == "":
					return fmt.Errorf("%s: a systemone step needs question and criteria (or choices)", p)
				case len(s.Criteria) > 0 && len(s.Choices) > 0:
					return fmt.Errorf("%s: set criteria (a yes/no question) or choices (pick one label), not both", p)
				case len(s.Criteria) == 0 && len(s.Choices) == 0:
					return fmt.Errorf("%s: a systemone step needs question and criteria (or choices)", p)
				}
				if len(s.Choices) == 1 {
					return fmt.Errorf("%s.choices: at least two labels are needed to choose between", p)
				}
				for label, meaning := range s.Choices {
					if strings.TrimSpace(label) == "" || strings.ContainsAny(label, " \t\n") {
						return fmt.Errorf("%s.choices: label %q must be non-empty and contain no whitespace", p, label)
					}
					if strings.TrimSpace(meaning) == "" {
						return fmt.Errorf("%s.choices.%s: say what the label means; the model chooses by it", p, label)
					}
				}
			} else if s.Prompt == "" {
				return fmt.Errorf("%s: a chat step needs prompt", p)
			}
			if s.Threshold <= 0 || s.Threshold > 1 {
				return fmt.Errorf("%s.threshold %v must be between 0 and 1", p, s.Threshold)
			}
			if s.Timeout < 0 {
				return fmt.Errorf("%s.timeout must be >= 0", p)
			}
		}
		if len(s.Choices) > 0 && (!s.SystemOne || s.Passthrough) {
			return fmt.Errorf("%s.choices applies only to a systemone step", p)
		}
		if s.Input != "" {
			if s.Passthrough || !s.IsCall() {
				return fmt.Errorf("%s.input applies only to a gate or chat step (a passthrough step sends the client's request as it is)", p)
			}
			if _, err := template.New("input").Funcs(templateFuncs).Parse(s.Input); err != nil {
				return fmt.Errorf("%s.input: %w", p, err)
			}
		}
		if s.MaxInputChars < 0 {
			return fmt.Errorf("%s.max_input_chars must be >= 0", p)
		}
		if s.MaxInputChars > 0 && (s.Passthrough || !s.IsCall()) {
			return fmt.Errorf("%s.max_input_chars applies only to a gate or chat step (a passthrough step sends the client's request as it is)", p)
		}
		if s.MaxInputChars > 0 && s.MaxInputChars < 200 {
			return fmt.Errorf("%s.max_input_chars %d is below 200, too little to judge by", p, s.MaxInputChars)
		}
		if s.Wait < 0 {
			return fmt.Errorf("%s.wait must be >= 0", p)
		}
		if (s.Wait > 0 || s.OnBusy != "") && !s.Passthrough {
			return fmt.Errorf("%s: wait and on_busy apply only to a passthrough step (a gate or chat leg has timeout and on_timeout)", p)
		}
		if len(s.StripWords) > 0 && !s.Passthrough {
			return fmt.Errorf("%s.strip_words: only a passthrough step forwards the client's messages", p)
		}
		for j, w := range s.StripWords {
			if strings.TrimSpace(w) == "" {
				return fmt.Errorf("%s.strip_words[%d] must not be empty", p, j)
			}
		}
		if s.When != "" {
			if _, err := compileWhen(s.When); err != nil {
				return fmt.Errorf("%s.when: %w", p, err)
			}
		}
	}
	// on_* names a LATER step, checked after every name is known (a jump may
	// forward to a step defined below it): backwards or to nowhere would loop
	// the walk or lose the jump at run time.
	for i := range r.Steps {
		s := &r.Steps[i]
		p := fmt.Sprintf("steps[%d]", i)
		for _, jump := range []struct{ key, to string }{{"on_timeout", s.OnTimeout}, {"on_error", s.OnError}} {
			if jump.to == "" {
				continue
			}
			j, ok := seen[jump.to]
			if !ok {
				return fmt.Errorf("%s.%s %q names no step", p, jump.key, jump.to)
			}
			if j <= i {
				return fmt.Errorf("%s.%s %q must name a later step (steps[%d] is not)", p, jump.key, jump.to, j)
			}
		}
		// on_busy hands the client's request on, so its target must forward
		// it too; later-only, like the jumps, so a chain of them ends.
		if s.OnBusy != "" {
			j, ok := seen[s.OnBusy]
			switch {
			case !ok:
				return fmt.Errorf("%s.on_busy %q names no step", p, s.OnBusy)
			case j <= i:
				return fmt.Errorf("%s.on_busy %q must name a later step (steps[%d] is not)", p, s.OnBusy, j)
			case !r.Steps[j].Passthrough:
				return fmt.Errorf("%s.on_busy %q must name a passthrough step (it takes the client's whole request)", p, s.OnBusy)
			}
		}
	}
	if r.FailAfter < 0 {
		return fmt.Errorf("availability.fail_after must be >= 0")
	}
	if st := r.Sticky; st != nil {
		if st.TTL <= 0 {
			return fmt.Errorf("sticky.ttl must be > 0")
		}
		if st.Unless != "" {
			if _, err := compileWhen(st.Unless); err != nil {
				return fmt.Errorf("sticky.unless: %w", err)
			}
		}
		passthrough := false
		for i := range r.Steps {
			passthrough = passthrough || r.Steps[i].Passthrough
		}
		if !passthrough {
			return fmt.Errorf("sticky: the rules have no passthrough step, and only a passthrough step's choice is kept")
		}
	}
	// At least one terminal path (docs/hybrid.md): an answer step always
	// ends the run, and a step with no when always runs. A program whose
	// every step carries a when that can render false has no way to
	// finish — it answers an empty 200 forever — so it is refused here.
	// A rules file of call steps only also finishes (the last result
	// answers), and one answer step anywhere is enough.
	hasTerminal := false
	for i := range r.Steps {
		if r.Steps[i].Answer != "" || r.Steps[i].When == "" {
			hasTerminal = true
			break
		}
	}
	if !hasTerminal {
		return fmt.Errorf("rules: steps: the program needs a terminal path: at least one answer step, or one step with no when (a program whose every step can be skipped answers nothing)")
	}
	return nil
}

// compileWhen parses a when template once, at load.
func compileWhen(when string) (*whenTemplate, error) { return parseWhen(when) }
