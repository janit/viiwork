package hybrid

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"text/template"
)

// whenTemplate is a compiled when: template.
type whenTemplate struct {
	tmpl *template.Template
}

// parseWhen compiles a when template once, at load, so a syntax error is a
// validation error and not a surprise at run time.
func parseWhen(when string) (*whenTemplate, error) {
	tmpl, err := template.New("when").Parse(when)
	if err != nil {
		return nil, err
	}
	return &whenTemplate{tmpl: tmpl}, nil
}

// render evaluates the template against the run's data and reads its output
// as a boolean: "true"/"false" (any case), or a number (nonzero is true).
// Anything else is an error, which the walker treats as "skip the step and
// annotate" — a rules file whose condition cannot be read must not take the
// request down.
func (w *whenTemplate) render(data any) (bool, error) {
	if w == nil {
		return true, nil
	}
	var buf bytes.Buffer
	if err := w.tmpl.Execute(&buf, data); err != nil {
		return false, err
	}
	out := strings.TrimSpace(buf.String())
	switch strings.ToLower(out) {
	case "true", "yes", "1":
		return true, nil
	case "false", "no", "0", "":
		return false, nil
	}
	if f, err := strconv.ParseFloat(out, 64); err == nil {
		return f != 0, nil
	}
	return false, fmt.Errorf("when rendered %q, which is not a boolean", out)
}
