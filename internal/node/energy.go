package node

import (
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/janit/viiwork/v2/energy"
	"github.com/janit/viiwork/v2/internal/clientuse"
	"github.com/janit/viiwork/v2/internal/config"
	"github.com/janit/viiwork/v2/internal/cost"
)

// entsoeBaseURL is the ENTSO-E Transparency Platform API the spot fetcher uses.
const entsoeBaseURL = "https://web-api.tp.entsoe.eu/api"

// openEnergy opens the machine's energy store (v1's startEnergyRecorder, less
// the recorder). gpuIDs is every card the collector reports, or every GPU
// named in models[].gpus when it reports none: attribution divides by total
// marginal draw across the machine.
//
// The store is labelled with what node power measures only when a reading is
// available. When power is unavailable nothing will be recorded anyway, and
// writing a placeholder would claim a provenance no reading ever had.
func openEnergy(cfg config.EnergyConfig, timezone string, gpuIDs []int, pw NodePower, logf func(string, ...any)) (*energy.Store, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		loc = time.UTC
	}
	source := ""
	if pw.Available() {
		source = pw.Source()
	}
	store, err := energy.Open(energy.Config{
		Dir:         cfg.Dir,
		GPUIDs:      gpuIDs,
		MinuteSlots: cfg.MinuteSlots,
		HourSlots:   cfg.HourSlots,
		DaySlots:    cfg.DaySlots,
		Location:    loc,
		Source:      source,
		Clients:     cfg.ClientsOn(),
		ClientLanes: cfg.ClientLanes,
	}, nil)
	if err != nil {
		return nil, err
	}
	if logf != nil {
		logf("[energy] recording every %s for %d GPUs into %s", cfg.SampleInterval.Duration, len(gpuIDs), cfg.Dir)
	}
	return store, nil
}

// gpuOwners maps every GPU index in models[].gpus to its model.
func gpuOwners(models []config.Model) map[int]string {
	owners := map[int]string{}
	for _, m := range models {
		for _, id := range m.GPUs {
			owners[id] = m.Name
		}
	}
	return owners
}

// modelGPUIDs is every GPU named in models[].gpus, sorted: the energy store's
// card list when the collector reports none.
func modelGPUIDs(models []config.Model) []int {
	return slices.Sorted(maps.Keys(gpuOwners(models)))
}

// gpuReadings is v1's readings closure: the latest sample of each card with
// power above 0, labelled with its owner. Owners are resolved on every sample,
// so a reload's new layout is used at once.
func gpuReadings(samples gpuLatest, gpuIDs []int, owners func() map[int]string) func() []energy.GPUReading {
	want := make(map[int]bool, len(gpuIDs))
	for _, id := range gpuIDs {
		want[id] = true
	}
	return func() []energy.GPUReading {
		owned := owners()
		latest := samples.Latest()
		sort.Slice(latest, func(i, j int) bool { return latest[i].GPUID < latest[j].GPUID })
		out := make([]energy.GPUReading, 0, len(latest))
		for _, s := range latest {
			if !want[s.GPUID] || s.PowerW <= 0 {
				continue
			}
			out = append(out, energy.GPUReading{GPUID: s.GPUID, Watts: s.PowerW, Model: owned[s.GPUID]})
		}
		return out
	}
}

// newRecorder attributes with the marginal whole-chassis split when node power
// is IPMI, and with energy.Direct when it is the GPUs' own sum, where a
// residual is not chassis overhead but idle draw on the cards (P6 Decision 3).
//
// A reading that is not available — including an IPMI or GPU reading gone
// stale because the tool stopped answering — is skipped, so the minute records
// fewer covered seconds rather than a remembered wattage. In the chassis case a
// stale BMC is also not replaced by the GPU sum NodePower falls back to: that
// measures something else, and the store is labelled as holding chassis draw.
func newRecorder(store *energy.Store, interval time.Duration, pw NodePower, readings func() []energy.GPUReading) *energy.Recorder {
	nodeWatts := func() (float64, bool) { return pw.Watts(), pw.Available() }
	if pw.Chassis() {
		chassisWatts := func() (float64, bool) {
			if !pw.Chassis() {
				return 0, false
			}
			return nodeWatts()
		}
		return energy.NewRecorder(store, interval, chassisWatts, readings, nil)
	}
	return energy.NewRecorderWithAttribution(store, interval, nodeWatts, readings, energy.Direct, nil)
}

// newCostTracker is v1's cost construction, reading power from pw. It returns
// nil when cost tracking is off: no bidding zone, or no API key.
func newCostTracker(cfg config.CostConfig, apiKey string, pw NodePower, logf func(string, ...any)) *cost.Tracker {
	if cfg.BiddingZone == "" {
		return nil
	}
	if apiKey == "" {
		logf("WARNING: cost section configured but ENTSOE_API_KEY not set, cost tracking disabled")
		return nil
	}
	fetcher := cost.NewSpotFetcher(apiKey, cfg.BiddingZone, entsoeBaseURL)
	tracker := cost.NewTracker(fetcher, cfg, pw)
	logf("cost tracking enabled (zone: %s)", cfg.BiddingZone)
	return tracker
}

// clientUse hands the ledger's minutes to the energy recorder. The energy
// package takes a function and knows nothing of requests; the ledger knows
// nothing of energy.
func clientUse(ledger *clientuse.Ledger) energy.ClientUseFunc {
	return func(bucketStart int64) []energy.ClientUse {
		taken := ledger.Take(bucketStart)
		out := make([]energy.ClientUse, len(taken))
		for i, u := range taken {
			out[i] = energy.ClientUse{Client: u.Client, Model: u.Model, BusyS: u.BusyS, Tokens: uint64(max(u.Tokens, 0))}
		}
		return out
	}
}
