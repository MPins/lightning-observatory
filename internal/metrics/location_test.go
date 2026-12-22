package metrics

import (
	"strings"
	"testing"

	"github.com/MPins/lightning-observatory/internal/geo"
	"github.com/MPins/lightning-observatory/internal/graph"
	"github.com/MPins/lightning-observatory/internal/graph/graphtest"
)

func testGeo(t *testing.T) Geo {
	t.Helper()
	countries, err := geo.ReadCountries(strings.NewReader(`1.0.0.0,1.0.0.255,AU
5.9.0.0,5.9.255.255,DE
2a01:4f8::,2a01:4f8:ffff:ffff:ffff:ffff:ffff:ffff,DE
`))
	if err != nil {
		t.Fatal(err)
	}
	asns, err := geo.ReadASNs(strings.NewReader(`1.0.0.0,1.0.0.255,13335,"Cloudflare, Inc."
5.9.0.0,5.9.255.255,24940,Hetzner Online GmbH
2a01:4f8::,2a01:4f8:ffff:ffff:ffff:ffff:ffff:ffff,24940,Hetzner Online GmbH
`))
	if err != nil {
		t.Fatal(err)
	}
	return Geo{Countries: countries, ASNs: asns}
}

// Nodes and their addresses:
//
//	A  IPv4 and IPv6 in Germany, same AS, and an onion: both
//	B  one IP in Australia, one in Germany: clearnet, two countries
//	C  onion only: tor
//	D  no address: none
//	E  a DNS name and an IP outside the table: clearnet, country ZZ, no AS
//
// Channels A-B 100, B-C 10, A-D 1 sat give capacities A 101, B 110, C 10,
// D 1, E 0.
func TestReachabilityAndLocation(t *testing.T) {
	a, b, c, d, e := graphtest.Key(1), graphtest.Key(2), graphtest.Key(3), graphtest.Key(4), graphtest.Key(5)
	g := graph.New()
	for pk, addrs := range map[graph.PubKey][]string{
		a: {"5.9.10.20:9735", "[2a01:4f8::1]:9735", "abcdefgh.onion:9735"},
		b: {"1.0.0.1:9735", "5.9.1.1:9735"},
		c: {"xyz.onion:9735"},
		d: nil,
		e: {"node.example.com:9735", "200.1.1.1:9735"},
	} {
		g.AddNode(graph.Node{PubKey: pk, Addresses: addrs, LastUpdate: now})
	}
	g.AddChannel(graph.Channel{ID: 1, Node1: a, Node2: b, CapacitySat: 100})
	g.AddChannel(graph.Channel{ID: 2, Node1: b, Node2: c, CapacitySat: 10})
	g.AddChannel(graph.Channel{ID: 3, Node1: a, Node2: d, CapacitySat: 1})

	got := parse(t, Encode(FromGraph(g, now, testGeo(t))))
	for k, w := range map[string]float64{
		`observatory_reachability_nodes{network="both"}`:             1,
		`observatory_reachability_nodes{network="clearnet"}`:         2,
		`observatory_reachability_nodes{network="tor"}`:              1,
		`observatory_reachability_nodes{network="none"}`:             1,
		`observatory_reachability_capacity_sats{network="both"}`:     50.5,
		`observatory_reachability_capacity_sats{network="clearnet"}`: 55,
		`observatory_reachability_capacity_sats{network="tor"}`:      5,
		`observatory_reachability_capacity_sats{network="none"}`:     0.5,
		// A counts once in Germany despite two German IPs.
		`observatory_country_nodes{country="DE"}`:                                 2,
		`observatory_country_nodes{country="AU"}`:                                 1,
		`observatory_country_nodes{country="ZZ"}`:                                 1,
		`observatory_country_capacity_sats{country="DE"}`:                         105.5,
		`observatory_country_capacity_sats{country="AU"}`:                         55,
		`observatory_country_capacity_sats{country="ZZ"}`:                         0,
		`observatory_asn_nodes{asn="24940",as_org="Hetzner Online GmbH"}`:         2,
		`observatory_asn_nodes{asn="13335",as_org="Cloudflare, Inc."}`:            1,
		`observatory_asn_capacity_sats{asn="24940",as_org="Hetzner Online GmbH"}`: 105.5,
	} {
		g, ok := got[k]
		switch {
		case !ok:
			t.Errorf("%s missing", k)
		case g != w:
			t.Errorf("%s = %v, want %v", k, g, w)
		}
	}
	// E has no AS, so only two ASN series.
	n := 0
	for k := range got {
		if strings.HasPrefix(k, "observatory_asn_nodes{") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d observatory_asn_nodes series, want 2", n)
	}
}

func TestNoGeoNoLocationMetrics(t *testing.T) {
	got := parse(t, Encode(FromGraph(testGraph(t), now, Geo{})))
	for k := range got {
		if strings.HasPrefix(k, "observatory_country_") || strings.HasPrefix(k, "observatory_asn_") {
			t.Errorf("%s present without the DB-IP tables", k)
		}
	}
}
