package basalt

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
			Name: "one 5090",
			Spec: engine.Spec{Name: "qwen4-35b-a3b", Path: "/p/Qwen4-35B-A3B-NVFP4.basalt",
				GPUs: []int{1}, Port: 18090, Context: 262144, Parallel: 2, Vendor: gpu.VendorNVIDIA},
			Options: "kv: nvfp4\n",
		},
		enginetest.Case{
			Name: "two cards, operator args",
			Spec: engine.Spec{Name: "fn", Path: "/p/fn.basalt", GPUs: []int{0, 1}, Port: 18091,
				Context: 131072, Parallel: 1, Args: []string{"--vision", "dynamic"}},
			Options: "gpu_mode: split\n",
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

func TestCommandGolden(t *testing.T) {
	cmd, err := New().Command(engine.Spec{Name: "qwen4-35b-a3b", Path: "/p/q.basalt",
		GPUs: []int{1}, Port: 18090, Context: 262144, Parallel: 2, Args: []string{"--ple-io", "ram"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"serve", "/p/q.basalt", "--alias", "qwen4-35b-a3b", "--host", "127.0.0.1",
		"--port", "18090", "--max-context", "262144", "--max-running", "2",
		"--gpu", "0", "--kv", "int8", "--ple-io", "ram"}
	if cmd.Path != "/opt/basalt/bin/basalt" || !slices.Equal(cmd.Args, want) {
		t.Errorf("got %s %q\nwant %q", cmd.Path, cmd.Args, want)
	}
	cmd, _ = New().Command(spec(t, engine.Spec{Name: "m", Path: "/m", GPUs: []int{2, 3}, Port: 1, Context: 1, Parallel: 1}, "gpu_mode: split\nkv: \"\"\n"))
	if !slices.Contains(cmd.Args, "--gpu-mode") || cmd.Args[slices.Index(cmd.Args, "--gpu")+1] != "0,1" || slices.Contains(cmd.Args, "--kv") {
		t.Errorf("two cards: %q", cmd.Args)
	}
	if _, err := New().Command(engine.Spec{Name: "m", Path: "/m", Port: 1, Context: 1, Parallel: 1}); err == nil {
		t.Error("a CPU backend must be refused")
	}
}

func TestValidateOptions(t *testing.T) {
	g := engine.Spec{Name: "m", Path: "/m", GPUs: []int{0}, Context: 1, Parallel: 1}
	for _, c := range []struct {
		s    engine.Spec
		opts string
		want string
	}{
		{g, "kv: int8\n", ""},
		{g, "gpu_mode: tensor\n", "models[0].basalt.gpu_mode \"tensor\" must be one of"},
		{g, "kvv: int8\n", "models[0].basalt: unknown key kvv"},
		{engine.Spec{Name: "m", Path: "/m", Context: 1, Parallel: 1}, "", "models[0].gpus: basalt runs on NVIDIA Blackwell"},
	} {
		err := New().ValidateOptions("models[0]", spec(t, c.s, c.opts))
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%q: %v, want %q", c.opts, err, c.want)
		}
	}
}

func serve(t *testing.T, routes map[string]struct {
	code int
	file string
}) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body, err := os.ReadFile(filepath.Join("testdata", rt.file))
		if err != nil {
			t.Error(err)
		}
		w.WriteHeader(rt.code)
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

type route = struct {
	code int
	file string
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestProbe(t *testing.T) {
	for _, c := range []struct {
		r        route
		ready    bool
		phase    string
		progress float64
	}{
		{route{503, "health-starting.json"}, false, "starting", -1},
		// 200 and status ok while loading: NOT ready
		{route{200, "health-loading.json"}, false, "loading", 0.425},
		{route{200, "health-ready.json"}, true, "", -1},
	} {
		p, err := New().Probe(ctx(t), serve(t, map[string]route{"/health": c.r}))
		if err != nil {
			t.Fatalf("%s: %v", c.r.file, err)
		}
		if p.Ready != c.ready || p.Phase != c.phase || p.Progress != c.progress {
			t.Errorf("%s: %+v", c.r.file, p)
		}
	}
}

func TestLoad(t *testing.T) {
	l, err := New().Load(ctx(t), engine.Spec{Parallel: 4, Context: 8192}, serve(t, map[string]route{"/metrics": {200, "metrics-busy.json"}}))
	if err != nil {
		t.Fatal(err)
	}
	if want := (engine.Load{Slots: 2, Busy: 2, Waiting: 1, CtxPerSlot: 131072}); l != want {
		t.Errorf("%+v, want %+v", l, want)
	}
	if _, err := New().Load(ctx(t), engine.Spec{Parallel: 1, Context: 1}, serve(t, map[string]route{"/metrics": {200, "metrics-noslots.json"}})); err == nil {
		t.Error("no live.slots must be an error, never an idle backend")
	}
}

func TestReadsImages(t *testing.T) {
	reads, ok, err := New().ReadsImages(ctx(t), engine.Spec{}, serve(t, map[string]route{"/health": {200, "health-ready.json"}}))
	if err != nil || !reads || !ok {
		t.Errorf("reads=%v ok=%v err=%v", reads, ok, err)
	}
}

// Captured verbatim from Basalt v0.8.0 serving Qwen4-35B-A3B NVFP4 on an RTX
// 5090 (forge-black, 2026-12-18): two slots of 131072, idle, no vision.
func TestCapturedQwen4(t *testing.T) {
	addr := serve(t, map[string]route{
		"/health":  {200, "health-qwen4-5090-captured.json"},
		"/metrics": {200, "metrics-qwen4-5090-captured.json"},
	})
	p, err := New().Probe(ctx(t), addr)
	if err != nil || !p.Ready {
		t.Errorf("Probe = %+v, %v", p, err)
	}
	l, err := New().Load(ctx(t), engine.Spec{Parallel: 2, Context: 131072}, addr)
	if want := (engine.Load{Slots: 2, CtxPerSlot: 131072}); err != nil || l != want {
		t.Errorf("Load = %+v, %v; want %+v", l, err, want)
	}
	reads, ok, err := New().ReadsImages(ctx(t), engine.Spec{}, addr)
	if err != nil || reads || !ok {
		t.Errorf("ReadsImages = %v %v %v, want no, said", reads, ok, err)
	}
}
