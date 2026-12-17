// Package geo looks up the country and autonomous system of an IP address
// in the DB-IP Lite databases (https://db-ip.com/db/lite.php, CC BY 4.0),
// read from local CSV files. No address is ever sent anywhere.
package geo

import (
	"cmp"
	"compress/gzip"
	"encoding/csv"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Unknown is DB-IP's country code for addresses it cannot place.
const Unknown = "ZZ"

// AS is an autonomous system.
type AS struct {
	Number uint32
	Org    string
}

// Table maps IP ranges to values.
type Table[T any] struct {
	ranges []ipRange[T] // sorted by start, not overlapping
}

type ipRange[T any] struct {
	start, end netip.Addr
	val        T
}

// Lookup returns the value of the range that holds ip.
func (t *Table[T]) Lookup(ip netip.Addr) (T, bool) {
	ip = ip.Unmap()
	// The last range that starts at or before ip.
	i, found := slices.BinarySearchFunc(t.ranges, ip, func(r ipRange[T], ip netip.Addr) int {
		return r.start.Compare(ip)
	})
	if !found {
		i--
	}
	if i < 0 || t.ranges[i].end.Compare(ip) < 0 {
		var zero T
		return zero, false
	}
	return t.ranges[i].val, true
}

// Len returns the number of ranges.
func (t *Table[T]) Len() int { return len(t.ranges) }

// LoadCountries reads a dbip-country-lite CSV file, gzipped when its name
// ends in .gz. Lines are start_ip,end_ip,country_code.
func LoadCountries(path string) (*Table[string], error) {
	return load(path, ReadCountries)
}

// LoadASNs reads a dbip-asn-lite CSV file, gzipped when its name ends in
// .gz. Lines are start_ip,end_ip,as_number,as_organization.
func LoadASNs(path string) (*Table[AS], error) {
	return load(path, ReadASNs)
}

// ReadCountries reads the country CSV from r.
func ReadCountries(r io.Reader) (*Table[string], error) {
	codes := make(map[string]string) // shares one string per code
	return read(r, 3, func(f []string) (string, error) {
		c, ok := codes[f[2]]
		if !ok {
			c = strings.Clone(f[2])
			codes[c] = c
		}
		return c, nil
	})
}

// ReadASNs reads the ASN CSV from r.
func ReadASNs(r io.Reader) (*Table[AS], error) {
	orgs := make(map[string]string) // shares one string per organization
	return read(r, 4, func(f []string) (AS, error) {
		n, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			return AS{}, fmt.Errorf("as number %q: %w", f[2], err)
		}
		org, ok := orgs[f[3]]
		if !ok {
			org = strings.Clone(f[3])
			orgs[org] = org
		}
		return AS{Number: uint32(n), Org: org}, nil
	})
}

func load[T any](path string, readFn func(io.Reader) (*Table[T], error)) (*Table[T], error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		defer gz.Close()
		r = gz
	}
	t, err := readFn(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return t, nil
}

func read[T any](r io.Reader, fields int, parse func([]string) (T, error)) (*Table[T], error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = fields
	cr.ReuseRecord = true
	var t Table[T]
	for line := 1; ; line++ {
		f, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		start, err1 := netip.ParseAddr(f[0])
		end, err2 := netip.ParseAddr(f[1])
		if err := cmp.Or(err1, err2); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if start.Is4() != end.Is4() || end.Less(start) {
			return nil, fmt.Errorf("line %d: bad range %s-%s", line, start, end)
		}
		v, err := parse(f)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		t.ranges = append(t.ranges, ipRange[T]{start, end, v})
	}
	slices.SortFunc(t.ranges, func(a, b ipRange[T]) int { return a.start.Compare(b.start) })
	for i := 1; i < len(t.ranges); i++ {
		if t.ranges[i].start.Compare(t.ranges[i-1].end) <= 0 {
			return nil, fmt.Errorf("ranges overlap at %s", t.ranges[i].start)
		}
	}
	return &t, nil
}
