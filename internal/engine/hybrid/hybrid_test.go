package hybrid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/engine/enginetest"
)

const rulesYAML = `
steps:
  - name: gate
    model: gate-model
    systemone: true
    question: "is it drift"
    criteria: {"true": "y", "false": "n"}
  - name: out
    answer: 'drift: {{ index .Steps "gate" "p" }}'
`

func rulesFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manager.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func spec(path string) engine.Spec {
	return engine.Spec{
		Name: "manager", Path: path, Port: 41907,
		Context: 32768, Parallel: 2, Backends: 1,
	}
}

func TestConformance(t *testing.T) {
	t.Setenv("VIIWORK_SELF_API", "http://127.0.0.1:18086")
	path := rulesFile(t, rulesYAML)
	enginetest.Run(t, New(), enginetest.Case{
		Name: "cpu model",
		Spec: spec(path),
	})
}

func TestCommandLine(t *testing.T) {
	t.Setenv("VIIWORK_SELF_API", "http://127.0.0.1:18086")
	path := rulesFile(t, rulesYAML)
	cmd, err := New().Command(spec(path))
	if err != nil {
		t.Fatal(err)
	}
	if exe, err := os.Executable(); err == nil && cmd.Path != exe {
		t.Errorf("path = %q, want the running executable %q", cmd.Path, exe)
	}
	want := []string{"hybrid-backend", "--rules", path, "--listen", "127.0.0.1:41907",
		"--api", "http://127.0.0.1:18086", "--name", "manager", "--parallel", "2"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("args =\n%v\nwant\n%v", cmd.Args, want)
	}
}

func TestOperatorArgsLast(t *testing.T) {
	t.Setenv("VIIWORK_SELF_API", "http://127.0.0.1:18086")
	path := rulesFile(t, rulesYAML)
	s := spec(path)
	s.Args = []string{"--extra", "1"}
	cmd, err := New().Command(s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cmd.Args[len(cmd.Args)-2:], []string{"--extra", "1"}) {
		t.Errorf("operator args not last: %v", cmd.Args)
	}
}

func TestCommandRefusesBadRules(t *testing.T) {
	t.Setenv("VIIWORK_SELF_API", "http://127.0.0.1:18086")
	// A rules file that calls the hybrid itself: refused before a backend
	// starts (the strata discipline).
	path := rulesFile(t, "steps:\n  - name: a\n    model: manager\n    prompt: p\n")
	if _, err := New().Command(spec(path)); err == nil {
		t.Fatal("Command accepted rules calling the hybrid itself")
	}
}

func TestCommandRefusesMissingRules(t *testing.T) {
	if _, err := New().Command(spec("/nonexistent/manager.yaml")); err == nil {
		t.Fatal("Command accepted a missing rules file")
	}
}

func TestProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","model":"manager"}`))
	}))
	defer srv.Close()
	p, err := New().Probe(context.Background(), srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if !p.Ready {
		t.Errorf("probe = %+v, want ready", p)
	}
}

func TestProbeNotReady(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	p, err := New().Probe(context.Background(), srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if p.Ready {
		t.Error("probe said ready for a 503")
	}
}

func TestLoadImmediate(t *testing.T) {
	// No weights, no load: the backend is ready the moment it listens, and
	// the slots are the model's parallel.
	load, err := New().Load(context.Background(), spec("x"), "127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if load.Slots != 2 || load.CtxPerSlot != 32768 {
		t.Errorf("load = %+v", load)
	}
}

func TestStartupTimeout(t *testing.T) {
	if d := New().DefaultStartupTimeout(); d != 30*time.Second {
		t.Errorf("DefaultStartupTimeout = %v, want 30s", d)
	}
}

func TestValidateOptions(t *testing.T) {
	good := rulesFile(t, rulesYAML)
	bad := rulesFile(t, "steps:\n  - name: a\n    model: manager\n    prompt: p\n")
	missing := "/nonexistent/manager.yaml"
	e := New()
	for _, tc := range []struct{ path, want string }{
		{good, ""},
		{bad, "steps[0]"},
		{missing, "nonexistent"},
	} {
		err := e.ValidateOptions("models[0]", spec(tc.path))
		if tc.want == "" {
			if err != nil {
				t.Errorf("good rules refused: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ValidateOptions(%s) = %v, want it to name %q", tc.path, err, tc.want)
		}
	}
}

func TestValidateOptionsSelfName(t *testing.T) {
	// The loop guard needs the model's name: a rules file calling "manager"
	// is fine for a model named anything else.
	path := rulesFile(t, "steps:\n  - name: a\n    model: manager\n    prompt: p\n")
	s := spec(path)
	s.Name = "other"
	if err := New().ValidateOptions("models[0]", s); err != nil {
		t.Errorf("rules calling another model refused: %v", err)
	}
}

func TestRunsOnCPU(t *testing.T) {
	if !New().RunsOnCPU() {
		t.Error("hybrid must declare it runs on CPU: it has no weights and no cards")
	}
}

func TestDisplayName(t *testing.T) {
	if got := New().DisplayName(); got != "Hybrid" {
		t.Errorf("DisplayName() = %q", got)
	}
}

func TestSelfAPIEnv(t *testing.T) {
	// The node hands the backend its own API URL in the environment; the
	// engine passes it through as --api. Without it the backend cannot run,
	// and Command says so rather than launching a backend that would fail.
	t.Setenv("VIIWORK_SELF_API", "http://127.0.0.1:8086")
	path := rulesFile(t, rulesYAML)
	cmd, err := New().Command(spec(path))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Args, "http://127.0.0.1:8086") {
		t.Errorf("args missing the API URL: %v", cmd.Args)
	}
}

func TestSelfAPIEnvMissing(t *testing.T) {
	os.Unsetenv("VIIWORK_SELF_API")
	path := rulesFile(t, rulesYAML)
	if _, err := New().Command(spec(path)); err == nil {
		t.Error("Command succeeded with no VIIWORK_SELF_API: the backend would launch and fail to reach the node")
	}
}
