package geo

import (
	"net/netip"
	"os"
	"strings"
	"testing"
)

const countries = `0.0.0.0,0.255.255.255,ZZ
1.0.0.0,1.0.0.255,AU
5.9.0.0,5.9.255.255,DE
::,1fff:ffff:ffff:ffff:ffff:ffff:ffff:ffff,ZZ
2a01:4f8::,2a01:4f8:ffff:ffff:ffff:ffff:ffff:ffff,DE
`

// Out of order and with a gap, as the ASN file has gaps.
const asns = `5.9.0.0,5.9.255.255,24940,"Hetzner Online GmbH"
1.0.0.0,1.0.0.255,13335,"Cloudflare, Inc."
2a01:4f8::,2a01:4f8:ffff:ffff:ffff:ffff:ffff:ffff,24940,"Hetzner Online GmbH"
`

func TestLookup(t *testing.T) {
	ct, err := ReadCountries(strings.NewReader(countries))
	if err != nil {
		t.Fatal(err)
	}
	at, err := ReadASNs(strings.NewReader(asns))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ip      string
		country string // "" when not found
		asn     uint32 // 0 when not found
		org     string
	}{
		{"1.0.0.0", "AU", 13335, "Cloudflare, Inc."},
		{"1.0.0.255", "AU", 13335, "Cloudflare, Inc."},
		{"5.9.10.20", "DE", 24940, "Hetzner Online GmbH"},
		{"::ffff:5.9.10.20", "DE", 24940, "Hetzner Online GmbH"},
		{"2a01:4f8:10::1", "DE", 24940, "Hetzner Online GmbH"},
		{"0.1.2.3", "ZZ", 0, ""},
		{"1.0.1.0", "", 0, ""}, // in the gap between two ranges
		{"3000::1", "", 0, ""}, // IPv6 outside every range
		{"200.1.1.1", "", 0, ""},
	} {
		c, ok := ct.Lookup(netip.MustParseAddr(tc.ip))
		if !ok {
			c = ""
		}
		if c != tc.country {
			t.Errorf("%s: country %q, want %q", tc.ip, c, tc.country)
		}
		as, _ := at.Lookup(netip.MustParseAddr(tc.ip))
		if as.Number != tc.asn || as.Org != tc.org {
			t.Errorf("%s: AS %v, want %d %q", tc.ip, as, tc.asn, tc.org)
		}
	}
}

func TestReadErrors(t *testing.T) {
	for name, in := range map[string]string{
		"bad ip":        "1.0.0.x,1.0.0.255,AU\n",
		"reversed":      "1.0.0.255,1.0.0.0,AU\n",
		"mixed":         "1.0.0.0,::1,AU\n",
		"overlap":       "1.0.0.0,1.0.0.255,AU\n1.0.0.128,1.0.1.0,AU\n",
		"wrong columns": "1.0.0.0,1.0.0.255\n",
	} {
		if _, err := ReadCountries(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := ReadASNs(strings.NewReader("1.0.0.0,1.0.0.255,AS1,x\n")); err == nil {
		t.Error("bad AS number: no error")
	}
}

// TestLoadRealFiles reads the real DB-IP files when GEO_COUNTRY and
// GEO_ASN point to them.
func TestLoadRealFiles(t *testing.T) {
	cp, ap := os.Getenv("GEO_COUNTRY"), os.Getenv("GEO_ASN")
	if cp == "" || ap == "" {
		t.Skip("GEO_COUNTRY and GEO_ASN not set")
	}
	ct, err := LoadCountries(cp)
	if err != nil {
		t.Fatal(err)
	}
	at, err := LoadASNs(ap)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d country ranges, %d ASN ranges", ct.Len(), at.Len())
	c, _ := ct.Lookup(netip.MustParseAddr("1.1.1.1"))
	as, _ := at.Lookup(netip.MustParseAddr("1.1.1.1"))
	t.Logf("1.1.1.1: %s, AS%d %s", c, as.Number, as.Org)
}
