// Package metrics computes the phase 1 metrics from the graph and writes
// them in the Prometheus text exposition format. Everything is recomputed
// from the current graph on each scrape; history lives in Prometheus.
package metrics

import (
	"bytes"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Kind is a Prometheus metric type.
type Kind string

const (
	Gauge     Kind = "gauge"
	Counter   Kind = "counter"
	Histogram Kind = "histogram"
)

// Family is one metric with all its samples.
type Family struct {
	Name    string
	Help    string
	Kind    Kind
	Samples []Sample
}

// Sample is one line of a family. Suffix is added to the family name, for
// a histogram's _bucket, _sum and _count lines.
type Sample struct {
	Suffix string
	Labels []Label
	Value  float64
}

// Label is a label name and value.
type Label struct{ Name, Value string }

// Encode writes the families in the text exposition format, version 0.0.4.
func Encode(fams []Family) []byte {
	var b bytes.Buffer
	for _, f := range fams {
		b.WriteString("# HELP " + f.Name + " " + helpEscaper.Replace(f.Help) + "\n")
		b.WriteString("# TYPE " + f.Name + " " + string(f.Kind) + "\n")
		for _, s := range f.Samples {
			b.WriteString(f.Name + s.Suffix)
			if len(s.Labels) > 0 {
				b.WriteByte('{')
				for i, l := range s.Labels {
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteString(l.Name + `="` + labelEscaper.Replace(l.Value) + `"`)
				}
				b.WriteByte('}')
			}
			b.WriteString(" " + formatValue(s.Value) + "\n")
		}
	}
	return b.Bytes()
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
)

func formatValue(v float64) string {
	switch {
	case math.IsInf(v, +1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case math.IsNaN(v):
		return "NaN"
	case v == math.Trunc(v) && math.Abs(v) < 1e15:
		// Counts and satoshis read better without an exponent.
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// vec accumulates a family's values by up to two label values, then emits
// them sorted so the output is stable.
type vec struct {
	names []string
	vals  map[[2]string]float64
}

func newVec(names ...string) *vec {
	return &vec{names: names, vals: make(map[[2]string]float64)}
}

func (v *vec) add(delta float64, values ...string) {
	var k [2]string
	copy(k[:], values)
	v.vals[k] += delta
}

func (v *vec) family(name, help string, kind Kind) Family {
	keys := slices.SortedFunc(maps.Keys(v.vals), compareKeys)
	f := Family{Name: name, Help: help, Kind: kind}
	for _, k := range keys {
		s := Sample{Value: v.vals[k]}
		for i, n := range v.names {
			s.Labels = append(s.Labels, Label{n, k[i]})
		}
		f.Samples = append(f.Samples, s)
	}
	return f
}

// compareKeys sorts label values, numerically when both are numbers, so
// feature bits come out as 9, 11, 14 rather than 11, 14, 9.
func compareKeys(a, b [2]string) int {
	for i := range a {
		if c := compareValues(a[i], b[i]); c != 0 {
			return c
		}
	}
	return 0
}

func compareValues(a, b string) int {
	x, errA := strconv.ParseUint(a, 10, 64)
	y, errB := strconv.ParseUint(b, 10, 64)
	if errA == nil && errB == nil {
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	}
	return strings.Compare(a, b)
}

// single is a family with one unlabeled sample.
func single(name, help string, kind Kind, v float64) Family {
	return Family{Name: name, Help: help, Kind: kind, Samples: []Sample{{Value: v}}}
}
