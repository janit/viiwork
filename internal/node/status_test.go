package node

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/energy"
	"github.com/janit/viiwork/v2/internal/cost"
	"github.com/janit/viiwork/v2/internal/gpu"
	"github.com/janit/viiwork/v2/internal/perf"
	"github.com/janit/viiwork/v2/internal/proxy"
	"github.com/janit/viiwork/v2/meshapi"
)

type fakeEnergy struct{ day, month float64 }

func (f fakeEnergy) KWh24h() float64 { return f.day }
func (f fakeEnergy) KWh30d() float64 { return f.month }

type fakeCost struct{ available bool }

func (f fakeCost) Available() bool     { return f.available }
func (f fakeCost) EURPerHour() float64 { return 0.25 }
func (f fakeCost) TodayEUR() float64   { return 3.5 }
func (f fakeCost) Breakdown() cost.CostBreakdown {
	return cost.CostBreakdown{SpotCentsKWh: 4.1, TransferCentsKWh: 3.2, TaxCentsKWh: 2.8, VATPercent: 25.5, TotalCentsKWh: 12.7}
}

func statusFixture() StatusSources {
	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC)
	return StatusSources{
		Name:      "gb1",
		NodeID:    "viiwork-0123456789abcdef",
		Version:   "v2.0.0-test",
		APIPort:   8086,
		Advertise: func() netip.Addr { return netip.MustParseAddr("100.64.0.1") },
		Started:   now.Add(-90 * time.Second),
		Models: func() []meshapi.ModelStatus {
			return []meshapi.ModelStatus{
				{Name: "a", Engine: "llamacpp", Slots: 2, Backends: []meshapi.BackendStatus{{ID: "a/0", Status: "healthy", Slots: 2}}},
				{Name: "b", Engine: "llamacpp", Slots: 1, Backends: []meshapi.BackendStatus{{ID: "b/0", Status: "healthy", Slots: 1}}},
			}
		},
		QueueLen: func(m string) int {
			if m == "a" {
				return 2
			}
			return 0
		},
		Counters: func(m string) proxy.ModelCounters {
			if m == "a" {
				return proxy.ModelCounters{Requests: 5, Tokens: 120}
			}
			return proxy.ModelCounters{}
		},
		Perf: func(m string) (perf.Score, bool) {
			return perf.Score{OverheadMs: 400, MsPer1k: 5100, Samples: 7, Baseline: true, BaselineAge: 90 * time.Second}, m == "a"
		},
		GPUs:          fakeGPUs{{GPUID: 1, Utilization: 10, VRAMUsedMB: 100, VRAMTotalMB: 16000, PowerW: 20}, {GPUID: 0, Utilization: 90, VRAMUsedMB: 15000, VRAMTotalMB: 16000, PowerW: 150}},
		Inventory:     []gpu.Identity{{Index: 0, UUID: "GPU-aaaa", Name: "Test Card"}},
		Vendor:        gpu.VendorNVIDIA,
		Power:         NewNodePower(&fakeIPMI{watts: 412, available: true, source: "dcmi"}, nil, gpu.VendorNVIDIA, false),
		Energy:        fakeEnergy{1.5, 40.2},
		Cost:          fakeCost{available: true},
		PromptHistory: 1000,
		HostMemory:    func() (int64, int64) { return 64000, 12000 },
		Now:           func() time.Time { return now },
	}
}

func TestBuildStatusFull(t *testing.T) {
	st := BuildStatus(statusFixture())
	if st.Node != "gb1" || st.NodeID != "viiwork-0123456789abcdef" || st.Ver != "v2.0.0-test" || st.Addr != "100.64.0.1" || st.APIPort != 8086 || st.UptimeS != 90 {
		t.Errorf("S1 identity: %+v", st)
	}
	if st.HostMemTotalMB != 64000 || st.HostMemUsedMB != 12000 || st.PromptHistory != 1000 {
		t.Errorf("S1 memory/history: %+v", st)
	}
	if len(st.Models) != 2 || st.Models[0].Queued != 2 || st.Models[0].RequestsTotal != 5 || st.Models[0].TokensTotal != 120 || st.Models[1].Queued != 0 {
		t.Errorf("S1 models: %+v", st.Models)
	}
	if p := st.Models[0].Perf; p == nil || p.OverheadMs != 400 || p.MsPer1k != 5100 || p.Samples != 7 || p.BaselineAgeS != 90 {
		t.Errorf("S1 perf = %+v", p)
	}
	if st.Models[1].Perf != nil {
		t.Errorf("S1 perf for an unscored model = %+v, want absent", st.Models[1].Perf)
	}
	if len(st.GPUs) != 2 || st.GPUs[0].Index != 0 || st.GPUs[0].UUID != "GPU-aaaa" || st.GPUs[0].Name != "Test Card" || st.GPUs[0].Util != 90 || st.GPUs[0].PowerW != 150 ||
		st.GPUs[1].Index != 1 || st.GPUs[1].UUID != "" || st.GPUs[0].Vendor != "nvidia" || st.GPUs[1].Vendor != "nvidia" {
		t.Errorf("S1 GPUs: %+v", st.GPUs)
	}
	if st.Power != (meshapi.PowerInfo{Watts: 412, Available: true, Source: "dcmi"}) {
		t.Errorf("S1 power: %+v", st.Power)
	}
	if st.EnergyKWh24h != 1.5 || st.EnergyKWh30d != 40.2 {
		t.Errorf("S1 energy: %v %v", st.EnergyKWh24h, st.EnergyKWh30d)
	}
	if !st.Cost.Available || st.Cost.EURPerHour != 0.25 || st.Cost.TodayEUR != 3.5 || st.Cost.Breakdown == nil || st.Cost.Breakdown.VATPercent != 25.5 || st.Cost.Breakdown.TotalCentsKWh != 12.7 {
		t.Errorf("S1 cost: %+v", st.Cost)
	}
}

func TestBuildStatusOptional(t *testing.T) {
	s := statusFixture()
	s.Energy, s.Cost = nil, nil
	raw, _ := json.Marshal(BuildStatus(s))
	if strings.Contains(string(raw), "energy_kwh_24h") || !strings.Contains(string(raw), `"cost":{"available":false}`) {
		t.Errorf("S2: %s", raw)
	}

	s = statusFixture()
	s.Advertise = func() netip.Addr { return netip.Addr{} }
	s.Cost = fakeCost{available: false}
	if st := BuildStatus(s); st.Addr != "" || st.Cost.Available || st.Cost.Breakdown != nil {
		t.Errorf("S3: addr=%q cost=%+v", st.Addr, st.Cost)
	}

	s = statusFixture()
	s.Vendor, s.GPUs = gpu.VendorNone, nil
	if st := BuildStatus(s); len(st.GPUs) != 0 {
		t.Errorf("no GPUs: %+v", st.GPUs)
	}
}

func TestBuildStatusClientEnergy(t *testing.T) {
	src := statusFixture()
	src.ClientEnergy = func() (energy.ClientEnergy, bool) {
		return energy.ClientEnergy{Since: 1790000040, Through: 1790000100, Clients: []energy.ClientTotal{
			{Name: "factory-a", Wh: 18234.5123, W1m: 212.04, KWh24h: 1.4204, KWh30d: 31.8, BusyS: 412300, Tokens: 9120044},
		}}, true
	}
	ce := BuildStatus(src).ClientEnergy
	if ce == nil || ce.Since != 1790000040 || ce.Through != 1790000100 || len(ce.Clients) != 1 {
		t.Fatalf("client energy = %+v", ce)
	}
	want := meshapi.ClientEnergyEntry{Name: "factory-a", WhTotal: 18234.5, W1m: 212, KWh24h: 1.42, KWh30d: 31.8, BusySTotal: 412300, TokensTotal: 9120044}
	if ce.Clients[0] != want {
		t.Errorf("entry = %+v, want %+v", ce.Clients[0], want)
	}
}

// Off: a node that has nothing to say about clients serves the status it
// served before, byte for byte.
func TestBuildStatusWithoutClientsIsUnchanged(t *testing.T) {
	plain, err := json.Marshal(BuildStatus(statusFixture()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "client_energy") {
		t.Fatalf("a status with no client source mentions client_energy: %s", plain)
	}
	src := statusFixture()
	src.ClientEnergy = func() (energy.ClientEnergy, bool) { return energy.ClientEnergy{}, false }
	unnamed, _ := json.Marshal(BuildStatus(src))
	if string(unnamed) != string(plain) {
		t.Errorf("a store with no named client changed the status:\n%s\n%s", unnamed, plain)
	}
}

// engineFixture is three models: one of a registered engine with a known
// version, one parked, and one whose id this binary has no engine for.
func engineFixture(versions map[string]string) StatusSources {
	s := statusFixture()
	s.Models = func() []meshapi.ModelStatus {
		return []meshapi.ModelStatus{
			{Name: "a", Engine: "llamacpp", Slots: 2, Backends: []meshapi.BackendStatus{}},
			{Name: "p", Engine: "vllm", Backends: []meshapi.BackendStatus{}, Parked: true},
			{Name: "x", Engine: "not-an-engine", Backends: []meshapi.BackendStatus{}},
		}
	}
	s.EngineVersions = func() map[string]string { return versions }
	return s
}

func TestBuildStatusEngineNames(t *testing.T) {
	st := BuildStatus(engineFixture(map[string]string{"llamacpp": "b6123", "vllm": "0.31.0"}))
	for i, want := range []struct{ engine, name, version string }{
		{"llamacpp", "llama.cpp", "b6123"},
		{"vllm", "vLLM", "0.31.0"}, // parked: a dashboard draws this row too
		{"not-an-engine", "not-an-engine", ""},
	} {
		m := st.Models[i]
		if m.Engine != want.engine || m.EngineName != want.name || m.EngineVersion != want.version {
			t.Errorf("models[%d] = engine %q, name %q, version %q; want %q, %q, %q",
				i, m.Engine, m.EngineName, m.EngineVersion, want.engine, want.name, want.version)
		}
	}
}

// Absent is "cannot say": the key is off the JSON, never an empty string.
func TestBuildStatusEngineVersionAbsent(t *testing.T) {
	noSource := engineFixture(nil)
	noSource.EngineVersions = nil
	for name, s := range map[string]StatusSources{
		"no source":    noSource,
		"not read yet": engineFixture(nil),
		"no versioner": engineFixture(map[string]string{}),
	} {
		raw, err := json.Marshal(BuildStatus(s))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "engine_version") {
			t.Errorf("%s: the status carries engine_version: %s", name, raw)
		}
		if got := strings.Count(string(raw), `"engine_name"`); got != 3 {
			t.Errorf("%s: %d models carry engine_name, want all 3", name, got)
		}
	}
}

// The status can be published on the internet: a version and nothing else.
func TestBuildStatusEngineVersionIsOnlyAVersion(t *testing.T) {
	for _, tc := range []struct{ read, want string }{
		{"b6123", "b6123"},
		{"0.31.0", "0.31.0"},
		{"0.11.0rc1", "0.11.0rc1"},
		{"1.2.3+cu128", "1.2.3+cu128"},
		{"0.31.0 (/opt/venv/lib/python3.12)", ""},
		{"/usr/local/bin/llama-server", ""},
		{"b6123@build-host.example", ""},
		{"100.64.0.10:8080", ""},
		{"b6123\n", ""},
		{"", ""},
		{strings.Repeat("1", 41), ""},
	} {
		st := BuildStatus(engineFixture(map[string]string{"llamacpp": tc.read}))
		if got := st.Models[0].EngineVersion; got != tc.want {
			t.Errorf("version read as %q is published as %q, want %q", tc.read, got, tc.want)
		}
	}
}
