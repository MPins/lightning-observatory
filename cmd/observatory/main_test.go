package main

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MPins/lightning-observatory/internal/graph"
	"github.com/MPins/lightning-observatory/internal/graph/graphtest"
	"github.com/MPins/lightning-observatory/internal/metrics"
)

// flakySource hands out streams in order and the snapshot set last. The
// first failSubs resubscriptions fail, as while lnd restarts.
type flakySource struct {
	mu       sync.Mutex
	streams  []chan graph.Update
	subs     int
	failSubs int
	snap     graph.Snapshot
}

func (s *flakySource) Subscribe(context.Context) (<-chan graph.Update, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs > 0 && s.failSubs > 0 {
		s.failSubs--
		return nil, errors.New("connection refused")
	}
	ch := s.streams[s.subs]
	s.subs++
	return ch, nil
}

func (s *flakySource) Snapshot(context.Context) (graph.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap, nil
}

func (s *flakySource) setSnap(snap graph.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap = snap
}

func node(b byte) graph.Node {
	return graph.Node{PubKey: graphtest.Key(b), LastUpdate: time.Now()}
}

// scrape sums the samples of each metric name.
func scrape(t *testing.T, addr string) map[string]float64 {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sums := map[string]float64{}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		v, err := strconv.ParseFloat(line[i+1:], 64)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		name, _, _ := strings.Cut(line[:i], "{")
		sums[name] += v
	}
	return sums
}

// waitFor scrapes until the metric reaches want.
func waitFor(t *testing.T, addr, name string, want float64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := scrape(t, addr)[name]
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFollowResubscribes(t *testing.T) {
	defer func(lo, hi time.Duration) { retryMin, retryMax = lo, hi }(retryMin, retryMax)
	retryMin, retryMax = time.Millisecond, 10*time.Millisecond

	first, second := make(chan graph.Update), make(chan graph.Update)
	src := &flakySource{
		streams:  []chan graph.Update{first, second},
		failSubs: 1,
		snap:     graph.Snapshot{Nodes: []graph.Node{node(1)}},
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- follow(ctx, src, ln, metrics.Geo{}, time.Hour, time.Hour) }()

	waitFor(t, addr, "observatory_nodes", 1)

	// lnd goes away and comes back with a node announced meanwhile, which
	// only the new snapshot has.
	src.setSnap(graph.Snapshot{Nodes: []graph.Node{node(1), node(2)}})
	close(first)
	waitFor(t, addr, "observatory_nodes", 2)
	if got := scrape(t, addr)["observatory_stream_disconnects_total"]; got != 1 {
		t.Errorf("disconnects = %v, want 1", got)
	}

	// The new stream is applied.
	second <- graph.NodeUpdate{Node: node(3)}
	waitFor(t, addr, "observatory_nodes", 3)

	cancel()
	if err := <-done; err != nil {
		t.Errorf("follow returned %v, want nil after cancel", err)
	}
}
