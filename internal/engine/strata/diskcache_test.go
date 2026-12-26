package strata

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// diskCacheConfig is a config whose "exe" is a file with the given content.
func diskCacheConfig(t *testing.T, program string, args ...string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "strata")
	if err := os.WriteFile(exe, []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"exe": exe, "args": append([]string{"--max-context", "131072"}, args...),
		"model_name": "qwen3.8-flash-next-coder", "sampling": map[string]any{"temperature": 0.6},
	})
	if err != nil {
		t.Fatal(err)
	}
	return writeConfig(t, string(raw))
}

// started is the config file the command line names, and its "args".
func started(t *testing.T, e *Engine, path string) (string, []string) {
	t.Helper()
	cmd, err := e.Command(spec(t, coderSpec(path), "dir: /s/Strata"))
	if err != nil {
		t.Fatal(err)
	}
	name := cmd.Args[slices.Index(cmd.Args, "--config")+1]
	conf, err := readConfig(name)
	if err != nil {
		t.Fatal(err)
	}
	return name, conf.Args
}

const knows = "\x00--conversation-cache-mib\x00--conversation-spill-mib\x00"

func TestDiskCacheIsOffUnlessAsked(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	path := diskCacheConfig(t, knows)
	before, _ := os.ReadFile(path)

	name, args := started(t, New(), path)
	if name == path {
		t.Fatal("the backend starts with the operator's file: the disk cache is on")
	}
	if want := []string{"--max-context", "131072", "--conversation-spill-mib", "0"}; !slices.Equal(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
	raw, _ := os.ReadFile(name)
	if !strings.Contains(string(raw), `"temperature"`) {
		t.Errorf("the copy lost a key it does not know: %s", raw)
	}
	for p, want := range map[string]os.FileMode{name: 0o600, filepath.Dir(name): 0o700} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: mode %v (%v), want %v", p, info.Mode().Perm(), err, want)
		}
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("the operator's file was changed")
	}
}

func TestDiskCacheIsLeftAlone(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for name, path := range map[string]string{
		"a folder is named":           diskCacheConfig(t, knows, "--conversation-spill-dir", "/scratch/s"),
		"one joined argument":         diskCacheConfig(t, knows, "--conversation-spill-dir=/scratch/s"),
		"only persist":                diskCacheConfig(t, knows, "--conversation-spill-persist"),
		"already off":                 diskCacheConfig(t, knows, "--conversation-spill-mib", "0"),
		"the engine lacks the flag":   diskCacheConfig(t, "--conversation-cache-mib"),
		"the program cannot be read":  writeConfig(t, goodConfig),
		"asked for in upstream's app": writeConfig(t, strings.Replace(goodConfig, `"port"`, `"user_args": ["--conversation-spill-mib", "8192"], "port"`, 1)),
	} {
		if got, _ := started(t, New(), path); got != path {
			t.Errorf("%s: started with a copy", name)
		}
	}
}

// Every launch reads the operator's file again, and two backends do not share
// a copy.
func TestDiskCacheCopyFollowsTheFile(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	e, path := New(), diskCacheConfig(t, knows)
	first, _ := started(t, e, path)
	if other := e.configFor(path, 18081); other == first || filepath.Dir(other) != filepath.Dir(first) {
		t.Errorf("copies %s and %s: want two files in one directory", first, other)
	}
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, bytes.Replace(raw, []byte(`"131072"`), []byte(`"131072","--kv","int8"`), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(first)); err != nil { // a /tmp cleaner
		t.Fatal(err)
	}
	if _, args := started(t, e, path); !slices.Contains(args, "int8") {
		t.Errorf("args %q: the edit was not picked up", args)
	}
}

// A copy that cannot be written must not stop the model.
func TestDiskCacheWithoutATemporaryDirectory(t *testing.T) {
	path := diskCacheConfig(t, knows)
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone"))
	if got, _ := started(t, New(), path); got != path {
		t.Errorf("started with %s, want the operator's file", got)
	}
}

func TestContainsAcrossBlocks(t *testing.T) {
	flag := []byte(diskCacheOff)
	for _, at := range []int{0, 1<<20 - len(flag), 1<<20 - 5, 1 << 20, 3<<20 - 1} {
		data := append(append(bytes.Repeat([]byte{'x'}, at), flag...), "tail"...)
		if !contains(bytes.NewReader(data), flag) {
			t.Errorf("not found at offset %d", at)
		}
	}
	if contains(bytes.NewReader(bytes.Repeat([]byte("--conversation-spill-mi"), 1<<17)), flag) {
		t.Error("found in a program without it")
	}
}
