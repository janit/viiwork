package colibri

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
	"github.com/janit/viiwork/v2/internal/gpu"
	"gopkg.in/yaml.v3"
)

func TestConformance(t *testing.T) {
	enginetest.Run(t, New(),
		enginetest.Case{
			Name: "two cards",
			Spec: engine.Spec{Name: "qwen4-35b-a3b", Path: "/models/qwen4.colibri",
				GPUs: []int{0, 1}, Port: 18090, Context: 65536, Parallel: 2,
				Vendor: gpu.VendorNVIDIA},
			Options: "vram: 40\n",
		},
		enginetest.Case{
			Name: "cpu with operator args",
			Spec: engine.Spec{Name: "olmoe", Path: "/models/olmoe",
				Port: 18091, Context: 4096, Parallel: 1,
				Args: []string{"--max-queue", "0"}},
		},
	)
}

func spec(t *testing.T, s engine.Spec, options string) engine.Spec {
	t.Helper()
	if options != "" {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(options), &doc); err != nil {
			t.Fatal(err)
		}
		s.Options = *doc.Content[0]
	}
	return s
}

func newEngine(physical int) *Engine {
	e := New()
	e.nproc = func() int { return physical }
	return e
}

func TestCommandGolden(t *testing.T) {
	s := spec(t, engine.Spec{Name: "qwen4-35b-a3b", Path: "/models/qwen4.colibri",
		GPUs: []int{4, 5}, Port: 18090, Context: 131072, Parallel: 2, Backends: 1,
		Args: []string{"--max-queue", "2"}}, "vram: 30\n")
	cmd, err := newEngine(16).Command(s)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/opt/colibri/c/coli" {
		t.Errorf("Path = %q", cmd.Path)
	}
	want := []string{"serve", "--model", "/models/qwen4.colibri",
		"--host", "127.0.0.1", "--port", "18090", "--model-id", "qwen4-35b-a3b",
		"--kv-slots", "2", "--ctx", "131072",
		// the node's pin makes cards 4 and 5 the engine's 0 and 1
		"--gpu", "0,1", "--vram", "30",
		"--max-queue", "2"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("Args =\n %q\nwant\n %q", cmd.Args, want)
	}
	// one backend: colibri sizes its own team; the key is always cleared
	if !slices.Equal(cmd.Env, []string{"COLI_API_KEY="}) {
		t.Errorf("Env = %q", cmd.Env)
	}
}

func TestCommandCPU(t *testing.T) {
	s := spec(t, engine.Spec{Name: "m", Path: "/m", Port: 1, Context: 4096, Parallel: 1}, "binary: /x/coli\n")
	cmd, err := New().Command(s)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/x/coli" {
		t.Errorf("Path = %q", cmd.Path)
	}
	i := slices.Index(cmd.Args, "--gpu")
	if i < 0 || cmd.Args[i+1] != "none" {
		t.Errorf("a CPU backend must say --gpu none: %q", cmd.Args)
	}
	if slices.Contains(cmd.Args, "--vram") {
		t.Errorf("--vram on a CPU backend: %q", cmd.Args)
	}
}

func TestCommandSharesCoresBetweenBackends(t *testing.T) {
	s := engine.Spec{Name: "m", Path: "/m", GPUs: []int{0, 1}, Port: 1, Context: 8192, Parallel: 1, Backends: 5}
	cmd, err := newEngine(8).Command(s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Env, "OMP_NUM_THREADS=1") {
		t.Errorf("Env = %q, want OMP_NUM_THREADS=1 (8 cores over 5 backends)", cmd.Env)
	}
	s.Backends = 2
	cmd, _ = newEngine(32).Command(s)
	if !slices.Contains(cmd.Env, "OMP_NUM_THREADS=16") {
		t.Errorf("Env = %q, want OMP_NUM_THREADS=16", cmd.Env)
	}
}

func TestValidateOptions(t *testing.T) {
	e := New()
	gpuSpec := engine.Spec{Name: "m", Path: "/m", GPUs: []int{0}, Context: 1, Parallel: 1}
	cpuSpec := engine.Spec{Name: "m", Path: "/m", Context: 1, Parallel: 1}
	for _, c := range []struct {
		spec    engine.Spec
		options string
		want    string
	}{
		{gpuSpec, "vram: 12\n", ""},
		{gpuSpec, "vram: -1\n", "models[0].colibri.vram -1 must not be negative"},
		{cpuSpec, "vram: 12\n", "models[0].colibri.vram is a GPU budget"},
		{gpuSpec, "binary: \"\"\n", "models[0].colibri.binary must not be empty"},
		{gpuSpec, "vram_gb: 12\n", "models[0].colibri: unknown key vram_gb"},
	} {
		err := e.ValidateOptions("models[0]", spec(t, c.spec, c.options))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%q: %v", c.options, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%q: error %v, want %q", c.options, err, c.want)
		}
	}
}

// serve answers /health with a testdata file and a status code.
func serve(t *testing.T, code int, file string) string {
	t.Helper()
	var body []byte
	if file != "" {
		var err error
		if body, err = os.ReadFile(filepath.Join("testdata", file)); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestProbe(t *testing.T) {
	for _, c := range []struct {
		code  int
		file  string
		ready bool
		phase string
	}{
		{200, "health-qwen4-idle.json", true, ""},
		{503, "health-restarting.json", false, "restarting"},
		{503, "health-engine-down.json", false, ""},
		{200, "", false, ""}, // a 200 that is not the document
	} {
		p, err := New().Probe(ctx(t), serve(t, c.code, c.file))
		if err != nil {
			t.Fatalf("%s: an answer is not an error: %v", c.file, err)
		}
		if p.Ready != c.ready || p.Phase != c.phase || p.Progress != -1 {
			t.Errorf("%s: %+v, want ready=%v phase=%q", c.file, p, c.ready, c.phase)
		}
		if !p.Ready && p.Reason == "" {
			t.Errorf("%s: not ready without a reason", c.file)
		}
	}
}

func TestLoad(t *testing.T) {
	s := engine.Spec{Parallel: 4, Context: 65536}
	l, err := New().Load(ctx(t), s, serve(t, 200, "health-qwen4-busy.json"))
	if err != nil {
		t.Fatal(err)
	}
	// the engine's own figures, not the Spec's
	want := engine.Load{Slots: 2, Busy: 2, Waiting: 1, CtxPerSlot: 131072}
	if l != want {
		t.Errorf("Load = %+v, want %+v", l, want)
	}
}

func TestLoadWithoutSchedulerIsAnError(t *testing.T) {
	// what an unauthenticated probe of a keyed gateway gets: status only
	if _, err := New().Load(ctx(t), engine.Spec{Parallel: 1, Context: 1}, serve(t, 200, "health-unauthenticated.json")); err == nil {
		t.Error("a /health without the scheduler must be an error, never an idle backend")
	}
	if _, err := New().Load(ctx(t), engine.Spec{Parallel: 1, Context: 1}, serve(t, 503, "health-restarting.json")); err == nil {
		t.Error("a restarting gateway has no load to report")
	}
}

func TestReadsImages(t *testing.T) {
	for _, c := range []struct {
		file      string
		reads, ok bool
	}{
		{"health-qwen4-idle.json", true, true},
		{"health-text-only.json", false, true},
		{"health-unauthenticated.json", false, false},
	} {
		reads, ok, err := New().ReadsImages(ctx(t), engine.Spec{}, serve(t, 200, c.file))
		if err != nil || reads != c.reads || ok != c.ok {
			t.Errorf("%s: reads=%v ok=%v err=%v, want %v %v", c.file, reads, ok, err, c.reads, c.ok)
		}
	}
}

// Captured verbatim from colibri v2.4.0 serving Qwen4-35B-A3B UD-Q4_K_XL on an
// RTX 5090 (forge-black, 2026-12-18): one KV slot of 131072, idle.
func TestCapturedQwen4(t *testing.T) {
	addr := serve(t, 200, "health-qwen4-5090-captured.json")
	if p, err := New().Probe(ctx(t), addr); err != nil || !p.Ready {
		t.Errorf("Probe = %+v, %v", p, err)
	}
	l, err := New().Load(ctx(t), engine.Spec{Parallel: 1, Context: 131072}, addr)
	if want := (engine.Load{Slots: 1, CtxPerSlot: 131072}); err != nil || l != want {
		t.Errorf("Load = %+v, %v; want %+v", l, err, want)
	}
	if reads, ok, err := New().ReadsImages(ctx(t), engine.Spec{}, addr); err != nil || !reads || !ok {
		t.Errorf("ReadsImages = %v %v %v", reads, ok, err)
	}
}
