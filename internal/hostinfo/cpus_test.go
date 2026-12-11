package hostinfo

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fakeSysCPU writes a sysfs cpu directory: one cpuN per entry of lists, each
// with that core_cpus_list ("" = offline, no topology directory).
func fakeSysCPU(t *testing.T, file string, lists []string) string {
	t.Helper()
	root := t.TempDir()
	for i, l := range lists {
		d := filepath.Join(root, fmt.Sprintf("cpu%d", i))
		if l == "" {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Join(d, "topology"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "topology", file), []byte(l+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Siblings that are not CPUs must not count.
	if err := os.MkdirAll(filepath.Join(root, "cpufreq"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPhysicalOf(t *testing.T) {
	// 4 cores x 2 threads, Linux numbering: core k is CPUs k and k+4.
	smt2 := []string{"0,4", "1,5", "2,6", "3,7", "0,4", "1,5", "2,6", "3,7"}
	// 2 P-cores with 2 threads (0-1, 2-3) and 4 E-cores with one.
	hybrid := []string{"0-1", "0-1", "2-3", "2-3", "4", "5", "6", "7"}
	cases := []struct {
		name  string
		file  string
		lists []string
		n     int
		want  int
	}{
		{"SMT2, all CPUs allowed", "core_cpus_list", smt2, 8, 4},
		{"SMT2, cpuset of 4", "core_cpus_list", smt2, 4, 2},
		{"SMT2, one CPU allowed", "core_cpus_list", smt2, 1, 1},
		{"no SMT", "core_cpus_list", []string{"0", "1", "2", "3"}, 4, 4},
		{"older kernel: thread_siblings_list", "thread_siblings_list", smt2, 8, 4},
		{"hybrid P/E", "core_cpus_list", hybrid, 8, 6},
		{"offline CPUs skipped", "core_cpus_list", []string{"0,2", "1,3", "0,2", "", ""}, 3, 2},
	}
	for _, tc := range cases {
		got := physicalOf(tc.n, nil, fakeSysCPU(t, tc.file, tc.lists))
		if got != tc.want {
			t.Errorf("%s: physicalOf(%d) = %d, want %d", tc.name, tc.n, got, tc.want)
		}
	}
}

func TestPhysicalOfUnreadableKeepsN(t *testing.T) {
	if got := physicalOf(16, nil, filepath.Join(t.TempDir(), "missing")); got != 16 {
		t.Errorf("missing sysfs: got %d, want 16", got)
	}
	if got := physicalOf(16, nil, fakeSysCPU(t, "core_cpus_list", []string{"", ""})); got != 16 {
		t.Errorf("no topology: got %d, want 16", got)
	}
}

func TestPhysicalOfAllowedList(t *testing.T) {
	// 4 cores x 2 threads: core k is CPUs k and k+4.
	smt2 := []string{"0,4", "1,5", "2,6", "3,7", "0,4", "1,5", "2,6", "3,7"}
	hybrid := []string{"0-1", "0-1", "2-3", "2-3", "4", "5", "6", "7"}
	cases := []struct {
		name    string
		lists   []string
		allowed []int
		want    int
	}{
		{"every CPU", smt2, []int{0, 1, 2, 3, 4, 5, 6, 7}, 4},
		// The case the ratio got wrong: one thread of every core is still
		// every core.
		{"one thread per core", smt2, []int{0, 1, 2, 3}, 4},
		{"both threads of two cores", smt2, []int{0, 4, 1, 5}, 2},
		{"E-cores only", hybrid, []int{4, 5, 6, 7}, 4},
		{"one P-core", hybrid, []int{0, 1}, 1},
	}
	for _, tc := range cases {
		got := physicalOf(len(tc.allowed), tc.allowed, fakeSysCPU(t, "core_cpus_list", tc.lists))
		if got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
	// Allowed CPUs with no readable topology fall back to the ratio.
	if got := physicalOf(8, []int{40, 41}, fakeSysCPU(t, "core_cpus_list", smt2)); got != 4 {
		t.Errorf("unknown allowed CPUs: got %d, want the ratio's 4", got)
	}
}

func TestParseCPUList(t *testing.T) {
	cases := map[string][]int{
		"0-3":       {0, 1, 2, 3},
		"0-1,4,6-7": {0, 1, 4, 6, 7},
		"5":         {5},
		"":          nil,
		"0-":        nil,
		"3-1":       nil,
		"a":         nil,
	}
	for in, want := range cases {
		got := parseCPUList(in)
		if fmt.Sprint(got) != fmt.Sprint(want) || (got == nil) != (want == nil) {
			t.Errorf("parseCPUList(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAllowedCPUs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "status")
	if err := os.WriteFile(p, []byte("Name:\tx\nCpus_allowed:\tff\nCpus_allowed_list:\t0-3,8\nMems_allowed_list:\t0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(allowedCPUs(p)); got != "[0 1 2 3 8]" {
		t.Errorf("allowedCPUs = %s", got)
	}
	if allowedCPUs(filepath.Join(t.TempDir(), "missing")) != nil {
		t.Error("missing status file: want nil")
	}
}
