package systemone

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
)

// MinVersion is the oldest llama-server whose /v1/systemone this viiwork has
// verified: b12973 (clef-flash on sloth's RTX A4000, 2026-12-08). A build
// before the decision endpoint answers /health and /slots perfectly and 404s
// every question, so unlike every other engine's version line this one is a
// hard floor rather than a courtesy: the release manifest gates it at staging
// (internal/update/engines.go), which is where an operator learns it.
func (e *Engine) MinVersion() string { return "b12973" }

// buildRe reads the build number from either spelling llama-server has used,
// as the llamacpp engine does.
var buildRe = regexp.MustCompile(`(?m)^version: (?:[^\n]*\(build ([0-9]+)|([0-9]+) )`)

// Version runs `<binary> --version` and reports the build as "b<build>".
func (e *Engine) Version(ctx context.Context, s engine.Spec) (string, error) {
	o, err := options(s)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, o.Binary, "--version")
	// A wrapper script's children may hold the pipe after it exits; what was
	// printed by then is all the check needs.
	cmd.WaitDelay = 2 * time.Second
	out, runErr := cmd.CombinedOutput()
	if m := buildRe.FindSubmatch(out); m != nil {
		n := m[1]
		if len(n) == 0 {
			n = m[2]
		}
		return "b" + string(n), nil
	}
	if runErr != nil {
		return "", fmt.Errorf("%s --version: %v", o.Binary, runErr)
	}
	return "", fmt.Errorf("%s --version printed no build number", o.Binary)
}

// AtLeast compares build numbers, the llamacpp engine's rule.
func (e *Engine) AtLeast(installed, min string) (bool, error) {
	a, err := parseBuild(installed)
	if err != nil {
		return false, fmt.Errorf("installed version %q: %w", installed, err)
	}
	b, err := parseBuild(min)
	if err != nil {
		return false, fmt.Errorf("required version %q: %w", min, err)
	}
	return a >= b, nil
}

func parseBuild(v string) (int, error) {
	v = strings.TrimPrefix(v, "b")
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("not a build number")
	}
	return n, nil
}
