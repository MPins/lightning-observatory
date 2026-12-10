package metrics

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/MPins/lightning-observatory/internal/classify"
	"github.com/MPins/lightning-observatory/internal/graph"
	"github.com/MPins/lightning-observatory/internal/version"
)

// implementations is every classifier outcome. Per-implementation
// families always carry all of them, so a count that falls to zero stays
// a series instead of disappearing.
var implementations = []classify.Implementation{
	classify.LND, classify.CLN, classify.Eclair, classify.LDK, classify.Unknown,
}

// activeWithin is how recent a node's newest channel_update must be for
// the node to count as active: its implementation's refresh interval
// (docs/fingerprints.md) plus an hour, because lnd checks every 30 minutes
// and gossip takes time to spread. LDK leaves the interval to the
// application, so LDK and unknown nodes get the 14-day BOLT 7 pruning
// horizon.
var activeWithin = map[classify.Implementation]time.Duration{
	classify.LND:     25 * time.Hour,
	classify.CLN:     13*24*time.Hour + time.Hour,
	classify.Eclair:  10*24*time.Hour + time.Hour,
	classify.LDK:     14 * 24 * time.Hour,
	classify.Unknown: 14 * 24 * time.Hour,
}

// ageBuckets are the upper bounds of the update age histogram: 1 h, 1 d,
// 7 d and 14 d, the BOLT 7 pruning horizon.
var ageBuckets = []float64{3600, 86400, 7 * 86400, 14 * 86400}

// tops are the node counts of the concentration metric.
var tops = []int{10, 50, 100}

// FromGraph computes the graph metrics at time now. A node's capacity is
// the sum of its channels, so a channel counts for both of its nodes.
func FromGraph(g *graph.Graph, now time.Time) []Family {
	var (
		nodes     = newVec("implementation", "layer")
		conflicts = newVec("implementation")
		capacity  = newVec("implementation")
		featNodes = newVec("bit", "implementation")
		featCap   = newVec("bit", "implementation")
		active    = newVec("implementation")
		defaults  = newVec("implementation")
		policies  = newVec("disabled")
		ages      = make(map[classify.Implementation]*histogram)
		implOf    = make(map[graph.PubKey]classify.Implementation, g.NodeCount())
		nodeCaps  []float64
	)
	for _, impl := range implementations {
		for _, v := range []*vec{conflicts, capacity, active, defaults} {
			v.add(0, string(impl))
		}
		ages[impl] = &histogram{counts: make([]float64, len(ageBuckets))}
	}
	policies.add(0, "false")
	policies.add(0, "true")

	for n := range g.Nodes() {
		r := classify.Classify(n, g.ChannelsOf(n.PubKey))
		impl := string(r.Impl)
		implOf[n.PubKey] = r.Impl
		nodes.add(1, impl, string(r.Layer))
		if r.Conflict {
			conflicts.add(1, impl)
		}

		var (
			sats       int64
			newest     time.Time
			own        int
			allDefault = true
		)
		for c := range g.ChannelsOf(n.PubKey) {
			sats += c.CapacitySat
			p := c.Node1Policy
			if c.Node2 == n.PubKey {
				p = c.Node2Policy
			}
			if p == nil {
				continue
			}
			own++
			if p.LastUpdate.After(newest) {
				newest = p.LastUpdate
			}
			if !classify.IsDefaultPolicy(r.Impl, *p) {
				allDefault = false
			}
		}
		capacity.add(float64(sats), impl)
		nodeCaps = append(nodeCaps, float64(sats))
		for bit := range n.Features {
			b := strconv.FormatUint(uint64(bit), 10)
			featNodes.add(1, b, impl)
			featCap.add(float64(sats), b, impl)
		}
		if own > 0 && now.Sub(newest) <= activeWithin[r.Impl] {
			active.add(1, impl)
		}
		if own > 0 && allDefault {
			defaults.add(1, impl)
		}
	}

	var networkSats int64
	for c := range g.Channels() {
		networkSats += c.CapacitySat
		for _, side := range []struct {
			pk graph.PubKey
			p  *graph.Policy
		}{{c.Node1, c.Node1Policy}, {c.Node2, c.Node2Policy}} {
			if side.p == nil {
				continue
			}
			policies.add(1, strconv.FormatBool(side.p.Disabled))
			if side.p.LastUpdate.IsZero() {
				continue
			}
			impl, ok := implOf[side.pk]
			if !ok {
				impl = classify.Unknown
			}
			ages[impl].observe(now.Sub(side.p.LastUpdate).Seconds())
		}
	}

	return []Family{
		nodes.family("observatory_nodes",
			"Nodes by implementation and the classifier layer that decided it.", Gauge),
		conflicts.family("observatory_classifier_conflicts",
			"Nodes whose classifier layers point to different implementations, by the implementation chosen.", Gauge),
		capacity.family("observatory_capacity_sats",
			"Capacity of the channels of each implementation's nodes. A channel counts for both of its nodes, so the sum over implementations is twice the network capacity.", Gauge),
		featNodes.family("observatory_feature_nodes",
			"Nodes announcing each feature bit, by implementation.", Gauge),
		featCap.family("observatory_feature_capacity_sats",
			"Capacity of the nodes announcing each feature bit, by implementation. A channel counts for both of its nodes.", Gauge),
		ageFamily(ages),
		active.family("observatory_active_nodes",
			"Nodes whose newest channel_update is younger than their implementation's refresh interval plus an hour (14 days for LDK and unknown).", Gauge),
		policies.family("observatory_channel_policies",
			"Channel directions by the disabled flag of their latest channel_update.", Gauge),
		defaults.family("observatory_default_config_nodes",
			"Nodes whose own channel_updates all carry their implementation's default cltv_expiry_delta and proportional fee.", Gauge),
		topFamily(nodeCaps),
		single("observatory_nodes_holding_half_capacity",
			"Fewest nodes whose capacity adds up to half of the summed node capacity.", Gauge, halfHolders(nodeCaps)),
		single("observatory_channels", "Channels in the graph.", Gauge, float64(g.ChannelCount())),
		single("observatory_network_capacity_sats",
			"Capacity of all channels, each counted once.", Gauge, float64(networkSats)),
	}
}

// BuildInfo is a constant 1 labeled with the running build.
func BuildInfo(v version.Info) Family {
	return Family{
		Name: "observatory_build_info",
		Help: "A constant 1 labeled with the version and commit of the running build.",
		Kind: Gauge,
		Samples: []Sample{{
			Labels: []Label{{"version", v.Version}, {"revision", v.Revision}},
			Value:  1,
		}},
	}
}

type histogram struct {
	counts     []float64 // per bucket, not cumulative
	sum, count float64
}

func (h *histogram) observe(v float64) {
	if i, _ := slices.BinarySearch(ageBuckets, v); i < len(ageBuckets) {
		h.counts[i]++
	}
	h.sum += v
	h.count++
}

func ageFamily(ages map[classify.Implementation]*histogram) Family {
	f := Family{
		Name: "observatory_channel_update_age_seconds",
		Help: "Age of the latest channel_update of each channel direction, by the implementation of the node that sent it.",
		Kind: Histogram,
	}
	for _, impl := range implementations {
		h := ages[impl]
		label := Label{"implementation", string(impl)}
		var cum float64
		for i, le := range ageBuckets {
			cum += h.counts[i]
			f.Samples = append(f.Samples, Sample{Suffix: "_bucket",
				Labels: []Label{label, {"le", formatValue(le)}}, Value: cum})
		}
		f.Samples = append(f.Samples,
			Sample{Suffix: "_bucket", Labels: []Label{label, {"le", "+Inf"}}, Value: h.count},
			Sample{Suffix: "_sum", Labels: []Label{label}, Value: h.sum},
			Sample{Suffix: "_count", Labels: []Label{label}, Value: h.count})
	}
	return f
}

// topFamily sums the capacity of the largest nodes. Divided by
// sum(observatory_capacity_sats), it gives their share.
func topFamily(nodeCaps []float64) Family {
	slices.SortFunc(nodeCaps, func(a, b float64) int { return cmp.Compare(b, a) })
	f := Family{
		Name: "observatory_top_nodes_capacity_sats",
		Help: "Summed capacity of the top N nodes by capacity. A channel counts for both of its nodes; divide by sum(observatory_capacity_sats) for the share.",
		Kind: Gauge,
	}
	for _, n := range tops {
		var sum float64
		for _, c := range nodeCaps[:min(n, len(nodeCaps))] {
			sum += c
		}
		f.Samples = append(f.Samples, Sample{Labels: []Label{{"top", strconv.Itoa(n)}}, Value: sum})
	}
	return f
}

// halfHolders counts the largest nodes needed to reach half of the summed
// capacity. nodeCaps must be sorted, largest first.
func halfHolders(nodeCaps []float64) float64 {
	var total float64
	for _, c := range nodeCaps {
		total += c
	}
	var sum float64
	for i, c := range nodeCaps {
		if 2*sum >= total {
			return float64(i)
		}
		sum += c
	}
	return float64(len(nodeCaps))
}
