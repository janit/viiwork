package systemone

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/gpu"
	"gopkg.in/yaml.v3"
)

// yamlNode parses an options block as an operator would have written it under
// `systemone:`.
func yamlNode(t *testing.T, body string) yaml.Node {
	t.Helper()
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(body), &node); err != nil {
		t.Fatalf("options block: %v", err)
	}
	return node
}

func spec() engine.Spec {
	return engine.Spec{
		Name: "clef-flash", Path: "/models/Clef-Flash-Q8_0.gguf",
		GPUs: []int{0}, Port: 18198, Vendor: gpu.VendorNVIDIA,
		Context: 16384, Parallel: 4, Backends: 1,
	}
}

// TestCommandLineGolden pins the exact argument slice the verified bench run
// used (llama.cpp b12973 on sloth, 2026-12-08). A flag rename shows up here
// first.
func TestCommandLineGolden(t *testing.T) {
	e := newTest()
	e.nproc = func() int { return 4 }
	cmd, err := e.Command(spec())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--model", "/models/Clef-Flash-Q8_0.gguf",
		"--alias", "clef-flash",
		"--host", "127.0.0.1",
		"--port", "18198",
		"--ctx-size", "65536",
		"--parallel", "4",
		"--n-gpu-layers", "-1",
		"--slots", "--log-verbosity", "1",
		"--threads", "4",
	}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("args =\n%v\nwant\n%v", cmd.Args, want)
	}
	if cmd.Path != "llama-server" {
		t.Errorf("path = %q", cmd.Path)
	}
	for _, kv := range mallocEnv {
		if !slices.Contains(cmd.Env, kv) {
			t.Errorf("env missing %s", kv)
		}
	}
}

func TestOperatorArgsLast(t *testing.T) {
	e := newTest()
	s := spec()
	s.Args = []string{"--ubatch-size", "16384"}
	cmd, err := e.Command(s)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Args[len(cmd.Args)-2] != "--ubatch-size" || cmd.Args[len(cmd.Args)-1] != "16384" {
		t.Errorf("operator args not last: %v", cmd.Args)
	}
}

func TestCPUBackendNoGPU(t *testing.T) {
	e := newTest()
	s := spec()
	s.GPUs = nil
	cmd, err := e.Command(s)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(cmd.Args, "--n-gpu-layers")
	if i < 0 || cmd.Args[i+1] != "0" {
		t.Errorf("CPU backend should pin --n-gpu-layers 0, got %v", cmd.Args)
	}
}

func TestMmproj(t *testing.T) {
	e := newTest()
	s := spec()
	s.Options = yamlNode(t, "mmproj: /nonexistent/projector.gguf")
	if _, err := e.Command(s); err == nil || !strings.Contains(err.Error(), "systemone.mmproj") {
		t.Errorf("missing mmproj should fail Command naming the key, got %v", err)
	}
	// ReadsImages answers from the block, not the network.
	s.Options = yamlNode(t, "mmproj: /models/projector.gguf")
	reads, ok, err := e.ReadsImages(context.Background(), s, "127.0.0.1:1")
	if err != nil || !ok || !reads {
		t.Errorf("ReadsImages with mmproj = %v,%v,%v want true,true,nil", reads, ok, err)
	}
	reads, ok, err = e.ReadsImages(context.Background(), spec(), "127.0.0.1:1")
	if err != nil || !ok || reads {
		t.Errorf("ReadsImages without mmproj = %v,%v,%v want false,true,nil", reads, ok, err)
	}
}

func TestProbe(t *testing.T) {
	fixture := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		name          string
		healthCode    int
		modelsCode    int
		modelsBody    []byte
		wantReady     bool
		wantPhase     string
		wantReasonHas string
	}{
		{"decision model", http.StatusOK, http.StatusOK, fixture("models-decision.json"), true, "", ""},
		{"chat checkpoint", http.StatusOK, http.StatusOK, fixture("models-text.json"), false, "", "not a decision model"},
		{"still loading", http.StatusServiceUnavailable, 0, nil, false, "loading", ""},
		{"health nonsense", http.StatusTeapot, 0, nil, false, "", "HTTP 418"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/health":
					w.WriteHeader(c.healthCode)
					if c.healthCode == http.StatusOK {
						w.Write(fixture("health.json"))
					}
				case "/models":
					w.WriteHeader(c.modelsCode)
					w.Write(c.modelsBody)
				default:
					t.Errorf("unexpected probe path %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			e := New()
			p, err := e.Probe(context.Background(), strings.TrimPrefix(srv.URL, "http://"))
			if err != nil {
				t.Fatalf("Probe returned error %v; answering is never an error", err)
			}
			if p.Ready != c.wantReady {
				t.Errorf("Ready = %v, want %v (reason %q)", p.Ready, c.wantReady, p.Reason)
			}
			if c.wantPhase != "" && p.Phase != c.wantPhase {
				t.Errorf("Phase = %q, want %q", p.Phase, c.wantPhase)
			}
			if c.wantReasonHas != "" && !strings.Contains(p.Reason, c.wantReasonHas) {
				t.Errorf("Reason = %q, want it to contain %q", p.Reason, c.wantReasonHas)
			}
		})
	}
}

func TestProbeClosedPortIsError(t *testing.T) {
	e := New()
	if _, err := e.Probe(context.Background(), "127.0.0.1:1"); err == nil {
		t.Fatal("a closed port must be an error")
	}
}

func TestLoad(t *testing.T) {
	for _, c := range []struct {
		file  string
		slots int
		busy  int
		ctx   int64
	}{
		{"slots-idle.json", 4, 0, 16384},
		{"slots-busy.json", 4, 1, 16384},
	} {
		t.Run(c.file, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("testdata", c.file))
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write(body)
			}))
			defer srv.Close()
			e := New()
			l, err := e.Load(context.Background(), spec(), strings.TrimPrefix(srv.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			if l.Slots != c.slots || l.Busy != c.busy || l.CtxPerSlot != c.ctx {
				t.Errorf("Load = %+v, want slots %d busy %d ctx %d", l, c.slots, c.busy, c.ctx)
			}
		})
	}
}

// TestLoadSlotsDisabled pins that a server without --slots is an error, not
// a zero: the node must fall back to its own count, not publish "no slots".
func TestLoadSlotsDisabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer srv.Close()
	e := New()
	if _, err := e.Load(context.Background(), spec(), strings.TrimPrefix(srv.URL, "http://")); err == nil {
		t.Fatal("501 from /slots must be an error")
	}
}

func TestValidateOptions(t *testing.T) {
	e := New()
	if err := e.ValidateOptions("models[0]", spec()); err != nil {
		t.Fatalf("plain spec rejected: %v", err)
	}
	s := spec()
	s.Options = yamlNode(t, "threads: -1")
	if err := e.ValidateOptions("models[0]", s); err == nil || !strings.Contains(err.Error(), "models[0].systemone.threads") {
		t.Errorf("bad threads: %v", err)
	}
	s.Options = yamlNode(t, "no_such_key: 1")
	if err := e.ValidateOptions("models[0]", s); err == nil || !strings.Contains(err.Error(), "no_such_key") {
		t.Errorf("unknown key: %v", err)
	}
	s.Options = yamlNode(t, "mmproj: relative.gguf")
	if err := e.ValidateOptions("models[0]", s); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Errorf("relative mmproj: %v", err)
	}
}

func TestVersion(t *testing.T) {
	e := New()
	if got := e.MinVersion(); got != "b12973" {
		t.Errorf("MinVersion = %q", got)
	}
	for _, c := range []struct {
		installed, min string
		ok             bool
		wantErr        bool
	}{
		{"b12973", "b12973", true, false},
		{"b12972", "b12973", false, false},
		{"b13001", "b12973", true, false},
		{"12973", "b12973", true, false},
		{"garbage", "b12973", false, true},
	} {
		ok, err := e.AtLeast(c.installed, c.min)
		if (err != nil) != c.wantErr {
			t.Errorf("AtLeast(%q,%q) err = %v, wantErr %v", c.installed, c.min, err, c.wantErr)
		}
		if err == nil && ok != c.ok {
			t.Errorf("AtLeast(%q,%q) = %v, want %v", c.installed, c.min, ok, c.ok)
		}
	}
}

func TestOperatorMmapFlagsFollowTheBinary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flag  string
		facts helpFacts
		want  []string
	}{
		{"current mmap", "--mmap", pinnedBuild, []string{"--load-mode", "mmap"}},
		{"current no mmap", "--no-mmap", pinnedBuild, []string{"--load-mode", "none"}},
		{"build reading both", "--mmap", helpFacts{levelLogs: true, loadMode: true, noMmap: true}, []string{"--mmap"}},
		{"legacy build", "--no-mmap", helpFacts{}, []string{"--no-mmap"}},
		{"unknown build", "--mmap", unknownBuild, []string{"--mmap"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTest()
			e.help = func(string) helpFacts { return tc.facts }
			s := spec()
			s.Args = []string{tc.flag}
			cmd, err := e.Command(s)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(cmd.Args) - len(tc.want); n < 0 || !slices.Equal(cmd.Args[n:], tc.want) {
				t.Errorf("args end %v, want %v", cmd.Args, tc.want)
			}
		})
	}
}
