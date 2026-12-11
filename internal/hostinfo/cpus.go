package hostinfo

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// PhysicalCPUs is the number of physical cores this process may run on: the
// distinct cores among the CPUs it is allowed (its affinity, which a cpuset
// or taskset narrows), read from /proc/self/status and sysfs. Where those
// cannot be read it falls back to runtime.NumCPU scaled by the host's cores
// per hardware thread, and where topology cannot be read at all (not Linux)
// to runtime.NumCPU.
//
// llama.cpp's CPU work is bound by memory bandwidth and its threads meet at a
// barrier every op, so a second thread per core adds nothing and one thread
// delayed by a neighbour stalls them all. Field report 2026-12-10: GLM-5.3-
// Flash with experts in host RAM on a 64-core EPYC 7742 got --threads 128 and
// decoded at 0.9-2.6 tok/s beside a cargo build; --threads 48 gave 12-13.
func PhysicalCPUs() int {
	return physicalOf(runtime.NumCPU(), allowedCPUs("/proc/self/status"), "/sys/devices/system/cpu")
}

// allowedCPUs is the process's Cpus_allowed_list, or nil when it cannot be
// read or parsed.
func allowedCPUs(statusPath string) []int {
	b, err := os.ReadFile(statusPath)
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			return parseCPUList(strings.TrimSpace(v))
		}
	}
	return nil
}

// parseCPUList reads the kernel's list format ("0-3,8,10-11"), or nil on any
// malformed part.
func parseCPUList(s string) []int {
	if s == "" {
		return nil
	}
	var cpus []int
	for _, part := range strings.Split(s, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 {
			return nil
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return nil
			}
		}
		for c := a; c <= b; c++ {
			cpus = append(cpus, c)
		}
	}
	return cpus
}

// coreOf is a CPU's core under a sysfs cpu directory: its core_cpus_list
// (thread_siblings_list on older kernels), so a hybrid CPU whose P-cores
// have two threads and E-cores one counts each core once. ok is false for an
// offline CPU, which has no topology directory.
func coreOf(sysCPU string, cpu int) (string, bool) {
	d := filepath.Join(sysCPU, "cpu"+strconv.Itoa(cpu), "topology")
	b, err := os.ReadFile(filepath.Join(d, "core_cpus_list"))
	if err != nil {
		b, err = os.ReadFile(filepath.Join(d, "thread_siblings_list"))
	}
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

// physicalOf counts physical cores. With the allowed CPU list it is the
// distinct cores among them, so a cpuset of one thread per core keeps every
// core. Without it, n allowed CPUs are scaled by the ratio of distinct cores
// to online CPUs. A host whose topology cannot be read keeps n.
func physicalOf(n int, allowed []int, sysCPU string) int {
	if len(allowed) > 0 {
		cores := map[string]bool{}
		for _, c := range allowed {
			if core, ok := coreOf(sysCPU, c); ok {
				cores[core] = true
			}
		}
		if len(cores) > 0 {
			return len(cores)
		}
	}
	dirs, err := filepath.Glob(filepath.Join(sysCPU, "cpu[0-9]*"))
	if err != nil || len(dirs) == 0 {
		return n
	}
	cores := map[string]bool{}
	cpus := 0
	for _, d := range dirs {
		c, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(d), "cpu"))
		if err != nil {
			continue
		}
		if core, ok := coreOf(sysCPU, c); ok {
			cores[core] = true
			cpus++
		}
	}
	if cpus == 0 || len(cores) >= cpus {
		return n
	}
	if p := n * len(cores) / cpus; p >= 1 {
		return p
	}
	return 1
}
