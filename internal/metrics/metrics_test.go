package metrics

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MPins/lightning-observatory/internal/graph"
	"github.com/MPins/lightning-observatory/internal/graph/graphtest"
	"github.com/MPins/lightning-observatory/internal/version"
)

var now = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func policy(delta uint16, ppm uint32, age time.Duration, disabled bool) *graph.Policy {
	return &graph.Policy{TimeLockDelta: delta, FeeRatePPM: ppm, Disabled: disabled,
		LastUpdate: now.Add(-age)}
}

// testGraph has an lnd node A, a CLN node B and an unknown node C, all
// classified by their feature bits or by nothing:
//
//	A-B 1,000,000 sat: A (80, 1) 2 h old;  B (34, 10) 3 d old
//	A-C   500,000 sat: A (40, 100) 30 min old, disabled; C none
//	B-C   200,000 sat: B (34, 10) 20 d old; C (144, 1) 10 d old
func testGraph(t *testing.T) *graph.Graph {
	a, b, c := graphtest.Key(1), graphtest.Key(2), graphtest.Key(3)
	src := &graphtest.Source{Snap: graph.Snapshot{
		Nodes: []graph.Node{
			{PubKey: a, Features: graph.NewFeatures(31, 9)},
			{PubKey: b, Features: graph.NewFeatures(11, 9)},
			{PubKey: c},
		},
		Channels: []graph.Channel{
			{ID: 1, Node1: a, Node2: b, CapacitySat: 1_000_000,
				Node1Policy: policy(80, 1, 2*time.Hour, false),
				Node2Policy: policy(34, 10, 3*24*time.Hour, false)},
			{ID: 2, Node1: a, Node2: c, CapacitySat: 500_000,
				Node1Policy: policy(40, 100, 30*time.Minute, true)},
			{ID: 3, Node1: b, Node2: c, CapacitySat: 200_000,
				Node1Policy: policy(34, 10, 20*24*time.Hour, false),
				Node2Policy: policy(144, 1, 10*24*time.Hour, false)},
		},
	}}
	g, _, err := graph.Load(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// parse reads exposition text into "name{labels}" -> value, failing on a
// line that is neither a comment nor a sample.
func parse(t *testing.T, text []byte) map[string]float64 {
	t.Helper()
	got := make(map[string]float64)
	sc := bufio.NewScanner(bytes.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "# HELP ") || strings.HasPrefix(line, "# TYPE ") {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		v, err := strconv.ParseFloat(line[i+1:], 64)
		if i < 0 || err != nil {
			t.Fatalf("bad line %q", line)
		}
		got[line[:i]] = v
	}
	return got
}

func TestFromGraph(t *testing.T) {
	got := parse(t, Encode(FromGraph(testGraph(t), now, Geo{})))
	const day = 86400
	want := map[string]float64{
		`observatory_nodes{implementation="lnd",layer="features"}`:         1,
		`observatory_nodes{implementation="cln",layer="features"}`:         1,
		`observatory_nodes{implementation="unknown",layer="none"}`:         1,
		`observatory_classifier_conflicts{implementation="lnd"}`:           0,
		`observatory_capacity_sats{implementation="lnd"}`:                  750_000,
		`observatory_capacity_sats{implementation="cln"}`:                  600_000,
		`observatory_capacity_sats{implementation="unknown"}`:              350_000,
		`observatory_capacity_sats{implementation="eclair"}`:               0,
		`observatory_feature_nodes{bit="9",implementation="lnd"}`:          1,
		`observatory_feature_nodes{bit="9",implementation="cln"}`:          1,
		`observatory_feature_nodes{bit="31",implementation="lnd"}`:         1,
		`observatory_feature_capacity_sats{bit="11",implementation="cln"}`: 600_000,
		// A: newest 30 min; B: newest 3 d (< 13 d); C: 10 d (< 14 d).
		`observatory_active_nodes{implementation="lnd"}`:     1,
		`observatory_active_nodes{implementation="cln"}`:     1,
		`observatory_active_nodes{implementation="unknown"}`: 1,
		`observatory_active_nodes{implementation="ldk"}`:     0,
		`observatory_channel_policies{disabled="true"}`:      1,
		`observatory_channel_policies{disabled="false"}`:     4,
		// A has one non-default policy; both of B's are CLN defaults.
		`observatory_default_config_nodes{implementation="lnd"}`: 0,
		`observatory_default_config_nodes{implementation="cln"}`: 1,
		// lnd: 2 h and 30 min.
		`observatory_channel_update_age_seconds_bucket{implementation="lnd",le="3600"}`:  1,
		`observatory_channel_update_age_seconds_bucket{implementation="lnd",le="86400"}`: 2,
		`observatory_channel_update_age_seconds_bucket{implementation="lnd",le="+Inf"}`:  2,
		`observatory_channel_update_age_seconds_sum{implementation="lnd"}`:               9000,
		`observatory_channel_update_age_seconds_count{implementation="lnd"}`:             2,
		// cln: 3 d and 20 d.
		`observatory_channel_update_age_seconds_bucket{implementation="cln",le="86400"}`:   0,
		`observatory_channel_update_age_seconds_bucket{implementation="cln",le="604800"}`:  1,
		`observatory_channel_update_age_seconds_bucket{implementation="cln",le="1209600"}`: 1,
		`observatory_channel_update_age_seconds_bucket{implementation="cln",le="+Inf"}`:    2,
		`observatory_channel_update_age_seconds_sum{implementation="cln"}`:                 23 * day,
		`observatory_channel_update_age_seconds_count{implementation="eclair"}`:            0,
		// Node capacities 1.5 M, 1.2 M, 0.7 M: the first two pass half of 3.4 M.
		`observatory_top_nodes_capacity_sats{top="10"}`: 1_700_000,
		`observatory_nodes_holding_half_capacity`:       2,
		`observatory_channels`:                          3,
		`observatory_network_capacity_sats`:             1_700_000,
	}
	for k, w := range want {
		g, ok := got[k]
		switch {
		case !ok:
			t.Errorf("%s missing", k)
		case g != w:
			t.Errorf("%s = %v, want %v", k, g, w)
		}
	}
}

func TestInactiveAndConflict(t *testing.T) {
	a, b := graphtest.Key(1), graphtest.Key(2)
	g := graph.New()
	// An lnd node by its bits whose policy is Eclair's default: a conflict.
	// Its only update is 2 days old, older than lnd's 24 h refresh.
	g.AddNode(graph.Node{PubKey: a, Features: graph.NewFeatures(31)})
	g.AddNode(graph.Node{PubKey: b})
	g.AddChannel(graph.Channel{ID: 1, Node1: a, Node2: b, CapacitySat: 100,
		Node1Policy: policy(144, 200, 48*time.Hour, false)})

	got := parse(t, Encode(FromGraph(g, now, Geo{})))
	for k, w := range map[string]float64{
		`observatory_classifier_conflicts{implementation="lnd"}`: 1,
		`observatory_active_nodes{implementation="lnd"}`:         0,
		// b announced no policy, so it is neither active nor default.
		`observatory_active_nodes{implementation="unknown"}`: 0,
	} {
		if got[k] != w {
			t.Errorf("%s = %v, want %v", k, got[k], w)
		}
	}
}

// TestZombies checks that a node silent for a year leaves the node metrics
// and lands in the zombie families:
//
//	A  lnd by its bits, policy 2 h old: live
//	Z  lnd by its bits, announced 2 years ago, no policy: zombie
//	Y  no announcement, own policy 400 d old: zombie
//	O  announced 3 years ago, own policy 10 d old: live
//
// Channels A-Z 1,000, A-Y 100 and A-O 10 sat.
func TestZombies(t *testing.T) {
	a, z, y, o, n := graphtest.Key(1), graphtest.Key(2), graphtest.Key(3), graphtest.Key(4), graphtest.Key(5)
	const day = 24 * time.Hour
	// scid gives a channel ID at block h; channel 5 sets the tip at 10000.
	scid := func(h, i uint64) uint64 { return h<<40 | i }
	g := graph.New()
	g.AddNode(graph.Node{PubKey: a, Features: graph.NewFeatures(31)})
	g.AddNode(graph.Node{PubKey: z, Features: graph.NewFeatures(31)})
	g.AddNode(graph.Node{PubKey: y})
	g.AddNode(graph.Node{PubKey: o})
	g.AddNode(graph.Node{PubKey: n})
	// Old, one direction missing: zombie.
	g.AddChannel(graph.Channel{ID: scid(1000, 1), Node1: a, Node2: z, CapacitySat: 1000,
		Node1Policy: policy(80, 1, 2*time.Hour, false)})
	// Old, no channel_update at all: zombie.
	g.AddChannel(graph.Channel{ID: scid(1000, 2), Node1: a, Node2: y, CapacitySat: 100})
	// Old, both directions within 14 days: live.
	g.AddChannel(graph.Channel{ID: scid(1000, 3), Node1: a, Node2: o, CapacitySat: 10,
		Node1Policy: policy(80, 1, 2*time.Hour, false),
		Node2Policy: policy(144, 1, 10*day, false)})
	// Old, one direction 20 days old: zombie.
	g.AddChannel(graph.Channel{ID: scid(1000, 4), Node1: a, Node2: z, CapacitySat: 2000,
		Node1Policy: policy(80, 1, 2*time.Hour, false),
		Node2Policy: policy(80, 1, 20*day, false)})
	// Younger than 2016 blocks, no channel_update yet: live.
	g.AddChannel(graph.Channel{ID: scid(10000, 5), Node1: a, Node2: n, CapacitySat: 2})

	got := parse(t, Encode(FromGraph(g, now, Geo{})))
	for k, w := range map[string]float64{
		// Z and Y have only zombie channels; A, O and N have a live one.
		`observatory_zombie_nodes{implementation="lnd"}`:     1,
		`observatory_zombie_nodes{implementation="unknown"}`: 1,
		`observatory_zombie_nodes{implementation="cln"}`:     0,
		// Each end of channels 1, 2 and 4 adds half.
		`observatory_zombie_capacity_sats{implementation="lnd"}`:     3050,
		`observatory_zombie_capacity_sats{implementation="unknown"}`: 50,
		`observatory_nodes{implementation="lnd",layer="features"}`:   1,
		`observatory_nodes{implementation="unknown",layer="none"}`:   2,
		// Live nodes count only their live channels: A 10+2, O 10, N 2.
		`observatory_capacity_sats{implementation="lnd"}`:          6,
		`observatory_capacity_sats{implementation="unknown"}`:      6,
		`observatory_feature_nodes{bit="31",implementation="lnd"}`: 1,
		`observatory_reachability_nodes{network="none"}`:           3,
		// Only channel 3's policies reach the policy and age metrics.
		`observatory_channel_policies{disabled="false"}`:                         2,
		`observatory_channel_update_age_seconds_count{implementation="unknown"}`: 1,
		`observatory_channel_update_age_seconds_count{implementation="lnd"}`:     1,
		`observatory_zombie_channels`:                                            3,
		// The graph totals still count every channel.
		`observatory_channels`:              5,
		`observatory_network_capacity_sats`: 3112,
	} {
		if v, ok := got[k]; !ok || v != w {
			t.Errorf("%s = %v (present %v), want %v", k, v, ok, w)
		}
	}

	// Each end gets half of a channel, so live and zombie capacity add up
	// to the network capacity.
	var sum float64
	for k, v := range got {
		if strings.HasPrefix(k, "observatory_capacity_sats{") ||
			strings.HasPrefix(k, "observatory_zombie_capacity_sats{") {
			sum += v
		}
	}
	if w := got["observatory_network_capacity_sats"]; sum != w {
		t.Errorf("live + zombie capacity = %v, want the network capacity %v", sum, w)
	}
}

func TestEmptyGraph(t *testing.T) {
	got := parse(t, Encode(FromGraph(graph.New(), now, Geo{})))
	if v, ok := got[`observatory_nodes_holding_half_capacity`]; !ok || v != 0 {
		t.Errorf("half holders = %v, %v; want 0", v, ok)
	}
	if v, ok := got[`observatory_capacity_sats{implementation="lnd"}`]; !ok || v != 0 {
		t.Errorf("lnd capacity = %v, %v; want a 0 series", v, ok)
	}
}

func TestEncode(t *testing.T) {
	fams := []Family{
		{Name: "x_total", Help: "a \\ b\nc", Kind: Counter, Samples: []Sample{
			{Labels: []Label{{"k", "q\"\\\n"}}, Value: 3},
		}},
		BuildInfo(version.Info{Version: "v0.1.0", Revision: "abc"}),
		single("x_big", "h", Gauge, 2.5e9),
	}
	want := `# HELP x_total a \\ b\nc
# TYPE x_total counter
x_total{k="q\"\\\n"} 3
# HELP observatory_build_info A constant 1 labeled with the version and commit of the running build.
# TYPE observatory_build_info gauge
observatory_build_info{version="v0.1.0",revision="abc"} 1
# HELP x_big h
# TYPE x_big gauge
x_big 2500000000
`
	if got := string(Encode(fams)); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// BenchmarkFromGraph runs on a graph of mainnet size (about 17,000 nodes
// and 50,000 channels) to see how long a scrape holds the main loop.
func BenchmarkFromGraph(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 2))
	g := graph.New()
	const nodes, channels = 17_000, 50_000
	keys := make([]graph.PubKey, nodes)
	bitSets := []graph.Features{
		graph.NewFeatures(0, 5, 7, 9, 12, 14, 17, 19, 23, 27, 31, 45, 47, 55, 2023),
		graph.NewFeatures(1, 5, 7, 8, 11, 13, 14, 17, 25, 27, 35, 39, 47, 51),
		graph.NewFeatures(1, 7, 11, 13, 14, 17, 19, 37, 45, 47, 51),
		graph.NewFeatures(1, 7, 9, 13, 14, 17, 43, 47, 63),
	}
	for i := range keys {
		keys[i][0] = 0x02
		copy(keys[i][1:], fmt.Appendf(nil, "%032d", i))
		g.AddNode(graph.Node{PubKey: keys[i], Alias: fmt.Sprint("node", i),
			Features: bitSets[i%len(bitSets)]})
	}
	for i := range channels {
		// Skewed endpoints, so a few hubs have many channels.
		x, y := keys[int(r.ExpFloat64()*500)%nodes], keys[r.IntN(nodes)]
		g.AddChannel(graph.Channel{ID: uint64(i), Node1: x, Node2: y,
			CapacitySat: r.Int64N(10_000_000),
			Node1Policy: policy(80, 1, time.Duration(r.IntN(30*24))*time.Hour, false),
			Node2Policy: policy(34, 10, time.Duration(r.IntN(30*24))*time.Hour, r.IntN(10) == 0)})
	}
	b.ResetTimer()
	for b.Loop() {
		Encode(FromGraph(g, now, Geo{}))
	}
}
