// Command observatory reads the public Lightning graph and exports metrics
// about it for Prometheus.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/MPins/lightning-observatory/internal/geo"
	"github.com/MPins/lightning-observatory/internal/graph"
	"github.com/MPins/lightning-observatory/internal/metrics"
	"github.com/MPins/lightning-observatory/internal/source/lnd"
	"github.com/MPins/lightning-observatory/internal/version"
)

const usage = `observatory keeps the public Lightning graph in memory, read from an
lnd node over gRPC, classifies its nodes by implementation and serves
metrics about it for Prometheus at /metrics.

Usage:
  observatory --lnd.tlscert FILE --lnd.macaroon FILE [flags]

Example:
  observatory --lnd.host localhost:10009 \
    --lnd.tlscert ~/.lnd/tls.cert \
    --lnd.macaroon ~/.lnd/data/chain/bitcoin/mainnet/readonly.macaroon \
    --geo.country dbip-country-lite-2026-12.csv.gz \
    --geo.asn dbip-asn-lite-2026-12.csv.gz

Node location comes from the DB-IP Lite files (https://db-ip.com/db/lite.php,
CC BY 4.0), read once at startup; restart to use a newer month. Without
them, the country and ASN metrics are left out.

Flags:
`

func main() {
	var (
		showVersion = flag.Bool("version", false, "print the version and exit")
		cfg         lnd.Config
		logEvery    = flag.Duration("log-interval", time.Minute, "how often to log the graph size")
		// lnd prunes zombie channels hourly without telling the stream.
		refreshEvery = flag.Duration("refresh-interval", time.Hour, "how often to replace the graph with a new snapshot")
		metricsAddr  = flag.String("metrics.listen", "localhost:9850", "address to serve /metrics on")
		geoCountry   = flag.String("geo.country", "", "path to a DB-IP Lite country CSV file, gzipped or not")
		geoASN       = flag.String("geo.asn", "", "path to a DB-IP Lite ASN CSV file, gzipped or not")
	)
	flag.StringVar(&cfg.Host, "lnd.host", "localhost:10009", "lnd gRPC address")
	flag.StringVar(&cfg.TLSCertPath, "lnd.tlscert", "", "path to lnd's tls.cert (required)")
	flag.StringVar(&cfg.MacaroonPath, "lnd.macaroon", "", "path to a macaroon; readonly.macaroon is enough (required)")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Println("observatory", version.Get())
		return
	}
	var missing []string
	for _, f := range []struct{ name, value string }{
		{"lnd.tlscert", cfg.TLSCertPath},
		{"lnd.macaroon", cfg.MacaroonPath},
	} {
		if f.value == "" {
			missing = append(missing, "--"+f.name)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(flag.CommandLine.Output(), "observatory: missing %s\n\n", strings.Join(missing, " and "))
		flag.Usage()
		os.Exit(2)
	}

	// Ctrl-C and SIGTERM cancel ctx so run can return and clean up.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	loc, err := loadGeo(*geoCountry, *geoASN)
	if err == nil {
		err = run(ctx, cfg, loc, *metricsAddr, *logEvery, *refreshEvery)
	}
	if err != nil {
		slog.Error("observatory stopped", "err", err)
		os.Exit(1)
	}
}

// loadGeo reads the DB-IP tables whose paths are set.
func loadGeo(countryPath, asnPath string) (metrics.Geo, error) {
	var (
		loc metrics.Geo
		err error
	)
	if countryPath != "" {
		if loc.Countries, err = geo.LoadCountries(countryPath); err != nil {
			return loc, err
		}
		slog.Info("country database loaded", "ranges", loc.Countries.Len())
	}
	if asnPath != "" {
		if loc.ASNs, err = geo.LoadASNs(asnPath); err != nil {
			return loc, err
		}
		slog.Info("ASN database loaded", "ranges", loc.ASNs.Len())
	}
	// Parsing leaves about twice the tables' size in garbage; give it back
	// now rather than keep it until the heap grows again.
	debug.FreeOSMemory()
	return loc, nil
}

func run(ctx context.Context, cfg lnd.Config, loc metrics.Geo, metricsAddr string, logEvery, refreshEvery time.Duration) error {
	slog.Info("starting", "version", version.Get().String(), "lnd", cfg.Host)

	// Listen before loading the graph, so a busy port fails at once, but
	// serve only after: a scrape before then would see an empty graph.
	ln, err := net.Listen("tcp", metricsAddr)
	if err != nil {
		return fmt.Errorf("metrics: %w", err)
	}
	defer ln.Close()

	src, err := lnd.Dial(cfg)
	if err != nil {
		return err
	}
	defer src.Close()
	return follow(ctx, src, ln, loc, logEvery, refreshEvery)
}

// Waits before resubscribing after the stream ends, doubled after each
// failed attempt.
var retryMin, retryMax = time.Second, time.Minute

// follow loads the graph from src, keeps it up to date and serves its
// metrics on ln until ctx ends. When the stream ends it resubscribes and
// takes a new snapshot, since updates sent while it was down are lost.
func follow(ctx context.Context, src graph.Source, ln net.Listener, loc metrics.Geo, logEvery, refreshEvery time.Duration) error {
	build := version.Get()
	g, updates, err := graph.Load(ctx, src)
	if err != nil {
		return err
	}
	logSize(g, "graph loaded")
	tr := graph.NewTracker(g)
	st := stats{lastRefresh: time.Now()}

	// The graph is not safe for concurrent use, so a scrape asks this loop
	// for the metrics instead of reading the graph itself.
	scrapes := make(chan chan []byte)
	srv := &http.Server{Handler: metricsHandler(scrapes), ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	defer srv.Close()
	slog.Info("serving metrics", "addr", "http://"+ln.Addr().String()+"/metrics")

	type snapResult struct {
		snap  graph.Snapshot
		err   error
		epoch int
	}
	snaps := make(chan snapResult, 1)
	type subResult struct {
		updates <-chan graph.Update
		err     error
	}
	// Subscribing waits for the connection, so it runs aside and scrapes
	// are still answered meanwhile.
	subs := make(chan subResult, 1)

	var (
		// epoch counts the times the stream ended. A snapshot started in
		// an earlier epoch may miss updates sent while the stream was down.
		epoch int
		// synced is false from the end of a stream until a snapshot taken
		// after resubscribing replaces the graph.
		synced = true
		wait   = retryMin
		retry  <-chan time.Time
	)
	startRefresh := func() {
		tr.StartRefresh()
		e := epoch
		go func() {
			snap, err := src.Snapshot(ctx)
			snaps <- snapResult{snap, err, e}
		}()
	}
	retryLater := func() {
		slog.Info("retrying lnd", "in", wait)
		retry = time.After(wait)
		wait = min(2*wait, retryMax)
	}

	logTick := time.NewTicker(logEvery)
	defer logTick.Stop()
	refreshTick := time.NewTicker(refreshEvery)
	defer refreshTick.Stop()
	for {
		select {
		case u, ok := <-updates:
			if !ok {
				if ctx.Err() != nil {
					return nil
				}
				st.disconnects++
				slog.Warn("lnd graph stream closed; resubscribing")
				updates = nil
				epoch++
				synced = false
				retryLater()
				continue
			}
			tr.Apply(u)
			st.updates[updateType(u)]++

		case <-retry:
			retry = nil
			if updates == nil {
				go func() {
					ch, err := src.Subscribe(ctx)
					subs <- subResult{ch, err}
				}()
				continue
			}
			// A refresh from an old epoch is discarded when it returns,
			// and a new one starts then.
			if !tr.Refreshing() {
				startRefresh()
			}

		case r := <-subs:
			if r.err != nil {
				slog.Error("lnd resubscribe failed", "err", r.err)
				retryLater()
				continue
			}
			updates = r.updates
			if !tr.Refreshing() {
				startRefresh()
			}

		case <-refreshTick.C:
			// Out of sync, the retry above takes the next snapshot.
			if tr.Refreshing() || !synced {
				continue
			}
			startRefresh()

		case r := <-snaps:
			if r.err != nil || r.epoch != epoch {
				tr.AbortRefresh()
				if r.err != nil {
					st.refreshFailures++
					slog.Error("graph refresh failed; keeping the current graph", "err", r.err)
				}
				switch {
				case synced:
				case updates == nil:
					// Resubscribing; a snapshot follows it.
				case r.err != nil:
					// lnd is not answering yet.
					if retry == nil {
						retryLater()
					}
				default:
					startRefresh()
				}
				continue
			}
			tr.FinishRefresh(r.snap)
			st.lastRefresh = time.Now()
			if !synced {
				synced = true
				wait = retryMin
				logSize(tr.Graph(), "graph resynced")
				continue
			}
			logSize(tr.Graph(), "graph refreshed")

		case reply := <-scrapes:
			fams := metrics.FromGraph(tr.Graph(), time.Now(), loc)
			fams = append(fams, st.families()...)
			fams = append(fams, metrics.BuildInfo(build))
			reply <- metrics.Encode(fams)

		case err := <-serveErr:
			return fmt.Errorf("metrics: %w", err)

		case <-logTick.C:
			logSize(tr.Graph(), "graph")

		case <-ctx.Done():
			return nil
		}
	}
}

func logSize(g *graph.Graph, msg string) {
	slog.Info(msg, "nodes", g.NodeCount(), "channels", g.ChannelCount())
}

// metricsHandler serves /metrics by sending a reply channel to the main
// loop and writing what comes back.
func metricsHandler(scrapes chan<- chan []byte) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		reply := make(chan []byte, 1)
		select {
		case scrapes <- reply:
		case <-r.Context().Done():
			return
		}
		select {
		case body := <-reply:
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			w.Write(body)
		case <-r.Context().Done():
		}
	})
	return mux
}

// stats are the observatory's own metrics, kept by the main loop.
type stats struct {
	updates         [3]float64 // by updateTypes
	refreshFailures float64
	disconnects     float64
	lastRefresh     time.Time
}

var updateTypes = [...]string{"node", "policy", "closed"}

func updateType(u graph.Update) int {
	switch u.(type) {
	case graph.NodeUpdate:
		return 0
	case graph.PolicyUpdate:
		return 1
	default:
		return 2
	}
}

func (s *stats) families() []metrics.Family {
	updates := metrics.Family{
		Name: "observatory_updates_total",
		Help: "Updates received from the source's stream, by type.",
		Kind: metrics.Counter,
	}
	for i, t := range updateTypes {
		updates.Samples = append(updates.Samples, metrics.Sample{
			Labels: []metrics.Label{{Name: "type", Value: t}}, Value: s.updates[i]})
	}
	return []metrics.Family{
		updates,
		{
			Name: "observatory_refresh_failures_total",
			Help: "Periodic snapshots that failed; the graph was kept.",
			Kind: metrics.Counter, Samples: []metrics.Sample{{Value: s.refreshFailures}},
		},
		{
			Name: "observatory_stream_disconnects_total",
			Help: "Times the source's update stream ended; the observatory resubscribes and takes a new snapshot.",
			Kind: metrics.Counter, Samples: []metrics.Sample{{Value: s.disconnects}},
		},
		{
			Name: "observatory_last_refresh_timestamp_seconds",
			Help: "Unix time the graph was last built from a full snapshot.",
			Kind: metrics.Gauge, Samples: []metrics.Sample{{Value: float64(s.lastRefresh.Unix())}},
		},
	}
}
