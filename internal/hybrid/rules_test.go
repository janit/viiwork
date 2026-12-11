package hybrid

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

const managerRules = `
steps:
  - name: gate
    model: clef-flash
    systemone: true
    question: "Is this real drift?"
    criteria:
      "true": "real drift"
      "false": "a false alarm"
    timeout: 15s
  - name: judge
    model: glm-5.3-flash
    when: '{{ ge (index .Steps "gate" "p") 0.5 }}'
    prompt: |
      You are the drift judge. Evidence: {{ .Input }}
    temperature: 1.0
    timeout: 140s
    on_timeout: gate-answer
    on_error: gate-answer
  - name: gate-answer
    answer: 'drift: {{ if ge (index .Steps "gate" "p") 0.5 }}true{{ else }}false{{ end }}'
`

func TestParseManagerRules(t *testing.T) {
	r, err := Parse([]byte(managerRules), "manager")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(r.Steps) != 3 {
		t.Fatalf("steps = %d, want 3", len(r.Steps))
	}
	g := r.Steps[0]
	if !g.SystemOne || g.Model != "clef-flash" || g.Timeout.String() != "15s" {
		t.Errorf("gate step = %+v", g)
	}
	if len(g.Criteria) != 2 {
		t.Errorf("gate criteria = %v", g.Criteria)
	}
	j := r.Steps[1]
	if j.Temperature != 1.0 || j.OnTimeout != "gate-answer" || j.OnError != "gate-answer" {
		t.Errorf("judge step = %+v", j)
	}
	if r.Steps[2].Answer == "" {
		t.Errorf("gate-answer step = %+v", r.Steps[2])
	}
}

func TestDefaults(t *testing.T) {
	r, err := Parse([]byte("steps:\n  - name: a\n    model: m\n    prompt: p\n"), "hybrid")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r.Steps[0].Threshold != DefaultThreshold {
		t.Errorf("threshold = %v, want %v", r.Steps[0].Threshold, DefaultThreshold)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name, body, self, want string
	}{
		{
			name: "unknown key",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    bogus: 1\n",
			want: "bogus",
		},
		{
			name: "no steps",
			body: "steps: []\n",
			want: "steps",
		},
		{
			name: "duplicate name",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n  - name: a\n    answer: x\n",
			want: "steps[1].name",
		},
		{
			name: "empty name",
			body: "steps:\n  - name: \"\"\n    model: m\n    prompt: p\n",
			want: "steps[0].name",
		},
		{
			name: "neither call nor answer",
			body: "steps:\n  - name: a\n    prompt: p\n",
			want: "steps[0]",
		},
		{
			name: "both call and answer",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    answer: x\n",
			want: "steps[0]",
		},
		{
			name: "self reference",
			body: "steps:\n  - name: a\n    model: manager\n    prompt: p\n",
			self: "manager",
			want: "steps[0].model",
		},
		{
			name: "systemone without question",
			body: "steps:\n  - name: a\n    model: m\n    systemone: true\n    criteria:\n      x: y\n",
			want: "steps[0]",
		},
		{
			name: "systemone without criteria",
			body: "steps:\n  - name: a\n    model: m\n    systemone: true\n    question: q\n",
			want: "steps[0]",
		},
		{
			name: "chat without prompt",
			body: "steps:\n  - name: a\n    model: m\n",
			want: "steps[0]",
		},
		{
			name: "when does not parse",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    when: '{{ if }}'\n",
			want: "steps[0].when",
		},
		{
			name: "on_timeout names no step",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    on_timeout: nowhere\n",
			want: "steps[0].on_timeout",
		},
		{
			name: "on_error names an earlier step",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    on_error: a\n  - name: b\n    answer: x\n",
			want: "steps[0].on_error",
		},
		{
			name: "bad timeout",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    timeout: 5 parsecs\n",
			want: "steps[0].timeout",
		},
		{
			name: "threshold out of range",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    threshold: 1.5\n",
			want: "steps[0].threshold",
		}, {
			name: "wait on a chat step",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    wait: 1m\n",
			want: "steps[0]: wait and on_busy apply only to a passthrough step",
		},
		{
			name: "bad wait",
			body: fmt.Sprintf("steps:\n  - name: a\n    model: m\n    passthrough: true\n%s  - name: b\n    model: n\n    passthrough: true\n", "    wait: soon\n"),
			want: "steps[0].wait",
		},
		{
			name: "negative wait",
			body: fmt.Sprintf("steps:\n  - name: a\n    model: m\n    passthrough: true\n%s  - name: b\n    model: n\n    passthrough: true\n", "    wait: -1m\n"),
			want: "steps[0].wait must be >= 0",
		},
		{
			name: "on_busy to nowhere",
			body: fmt.Sprintf("steps:\n  - name: a\n    model: m\n    passthrough: true\n%s  - name: b\n    model: n\n    passthrough: true\n", "    on_busy: c\n"),
			want: "steps[0].on_busy \"c\" names no step",
		},
		{
			name: "on_busy backwards",
			body: "steps:\n  - name: a\n    model: m\n    passthrough: true\n  - name: b\n    model: n\n    passthrough: true\n    on_busy: a\n",
			want: "steps[1].on_busy \"a\" must name a later step",
		},
		{
			name: "on_busy to a chat step",
			body: "steps:\n  - name: a\n    model: m\n    passthrough: true\n    on_busy: b\n  - name: b\n    model: n\n    prompt: p\n",
			want: "must name a passthrough step",
		},
		{
			name: "bad fail_after",
			body: "availability:\n  fail_after: later\nsteps:\n  - name: a\n    model: m\n    prompt: p\n",
			want: "availability.fail_after",
		},
		{
			name: "negative fail_after",
			body: "availability:\n  fail_after: -5m\nsteps:\n  - name: a\n    model: m\n    prompt: p\n",
			want: "availability.fail_after must be >= 0",
		},
		{
			name: "input on a passthrough step",
			body: "steps:\n  - name: a\n    model: m\n    passthrough: true\n    input: '{{ .First }}'\n",
			want: "steps[0].input applies only to a gate or chat step",
		},
		{
			name: "input template that does not parse",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    input: '{{ .First '\n",
			want: "steps[0].input:",
		},
		{
			name: "max_input_chars on a passthrough step",
			body: "steps:\n  - name: a\n    model: m\n    passthrough: true\n    max_input_chars: 1000\n",
			want: "steps[0].max_input_chars applies only to a gate or chat step",
		},
		{
			name: "max_input_chars too small",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    max_input_chars: 50\n",
			want: "steps[0].max_input_chars 50 is below 200",
		},
		{
			name: "negative max_input_chars",
			body: "steps:\n  - name: a\n    model: m\n    prompt: p\n    max_input_chars: -1\n",
			want: "steps[0].max_input_chars must be >= 0",
		},
		{
			name: "unknown availability key",
			body: "availability:\n  after: 5m\nsteps:\n  - name: a\n    model: m\n    prompt: p\n",
			want: "after",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			self := tc.self
			if self == "" {
				self = "hybrid"
			}
			_, err := Parse([]byte(tc.body), self)
			if err == nil {
				t.Fatalf("Parse accepted:\n%s", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load("/nonexistent/manager.yaml"); err == nil {
		t.Fatal("Load of a missing file succeeded")
	}
}

func TestLoadRealFile(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/manager.yaml"
	if err := writeFile(path, managerRules); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if r.Steps[0].Name != "gate" {
		t.Errorf("steps = %+v", r.Steps)
	}
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func TestParseWaitOnBusyFailAfter(t *testing.T) {
	r, err := Parse([]byte(`
availability:
  fail_after: 15m
steps:
  - name: hard
    model: big
    passthrough: true
    wait: 5m
    on_busy: medium
  - name: medium
    model: mid
    passthrough: true
`), "hybrid")
	if err != nil {
		t.Fatal(err)
	}
	if r.FailAfter != 15*time.Minute || r.Steps[0].Wait != 5*time.Minute || r.Steps[0].OnBusy != "medium" {
		t.Errorf("got fail_after %v, wait %v, on_busy %q", r.FailAfter, r.Steps[0].Wait, r.Steps[0].OnBusy)
	}
}
