package remote

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/janit/viiwork/v2/internal/engine"
	"github.com/janit/viiwork/v2/internal/engine/enginetest"
	"gopkg.in/yaml.v3"
)

func spec() engine.Spec {
	return engine.Spec{Name: "b200-qwen", Path: "https://b200.example/v1", Port: 41913, Context: 65536, Parallel: 4, Backends: 1}
}

func withOptions(t *testing.T, s engine.Spec, block string) engine.Spec {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(block), &doc); err != nil {
		t.Fatal(err)
	}
	s.Options = *doc.Content[0]
	return s
}

func TestConformance(t *testing.T) {
	enginetest.Run(t, New(), enginetest.Case{Name: "remote model", Spec: spec()})
}

func TestCommand(t *testing.T) {
	t.Setenv("TEST_REMOTE_KEY", "sk-x")
	s := withOptions(t, spec(), "model: qwen3.8-flash-next\napi_key_env: TEST_REMOTE_KEY\nheader_timeout: 90s\n")
	cmd, err := New().Command(s)
	if err != nil {
		t.Fatal(err)
	}
	if exe, _ := os.Executable(); cmd.Path != exe {
		t.Errorf("path %q, want the node's own binary", cmd.Path)
	}
	want := []string{"remote-backend", "--listen", "127.0.0.1:41913", "--name", "b200-qwen",
		"--base-url", "https://b200.example/v1", "--model", "qwen3.8-flash-next", "--parallel", "4",
		"--key-env", "TEST_REMOTE_KEY", "--header-timeout", "1m30s"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("args =\n%q\nwant\n%q", cmd.Args, want)
	}
	if strings.Contains(strings.Join(cmd.Args, " "), "sk-x") {
		t.Error("the key is on the command line")
	}
}

func TestModelDefaultsToName(t *testing.T) {
	cmd, err := New().Command(spec())
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(cmd.Args, "--model"); cmd.Args[i+1] != "b200-qwen" {
		t.Errorf("model %q", cmd.Args[i+1])
	}
}

func TestRefuses(t *testing.T) {
	at := func(p string) engine.Spec { s := spec(); s.Path = p; return s }
	for _, c := range []struct {
		name, want string
		spec       engine.Spec
	}{
		{"a file path", "base URL", at("/models/x.gguf")},
		{"credentials in the URL", "credentials", at("https://u:p@b200.example/v1")},
		{"unknown key", "base_url", withOptions(t, spec(), "base_url: https://x/v1\n")},
		{"negative timeout", "header_timeout", withOptions(t, spec(), "header_timeout: -1s\n")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := New().ValidateOptions("models[0]", c.spec); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("validate: %v, want %q", err, c.want)
			}
			if _, err := New().Command(c.spec); err == nil {
				t.Fatal("Command accepted it")
			}
		})
	}
}

// The key's variable is checked at launch only: validation also runs in the
// setup wizard, which does not have the node's environment.
func TestKeyEnvCheckedAtLaunch(t *testing.T) {
	s := withOptions(t, spec(), "api_key_env: TEST_REMOTE_UNSET_KEY\n")
	if err := New().ValidateOptions("models[0]", s); err != nil {
		t.Fatal(err)
	}
	if _, err := New().Command(s); err == nil || !strings.Contains(err.Error(), "TEST_REMOTE_UNSET_KEY") {
		t.Fatalf("err = %v", err)
	}
	s.Env = map[string]string{"TEST_REMOTE_UNSET_KEY": "sk-y"}
	if _, err := New().Command(s); err != nil {
		t.Fatalf("key in models[].env refused: %v", err)
	}
}
