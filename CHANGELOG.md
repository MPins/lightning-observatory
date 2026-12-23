# Changelog

Releases follow [Semantic Versioning](https://semver.org/) with Go module
tags (`v0.1.0`). Versions stay below `v1` while the metrics may still
change; `v0.1.0` closes phase 1 of the [roadmap](docs/roadmap.md).

## v0.1.2 (2026-12-23)

### Added

- A header on the dashboard that links the repository. Externally shared
  dashboards leave out the dashboard links, so the Source link never
  reached them.

### Fixed

- Stat sparklines start at zero. Scaled from the series' minimum, a change
  of a few nodes in thousands drew a sawtooth across the Active nodes
  panel.

## v0.1.1 (2026-12-22)

### Added

- `Dockerfile` and an `observatory` service in `compose.yml`, started
  with the `observatory` profile and configured from `.env` (see
  `.env.example`): lnd's certificate and readonly macaroon in
  `secrets/lnd/`, the DB-IP files in `geo/`.
- `prometheus/prometheus.cloud.yml`: `prometheus.yml` plus a remote write
  of the observatory's series to Grafana Cloud, chosen with
  `PROMETHEUS_CONFIG` in `.env`. The instance ID and token are read from
  `prometheus/secrets/`, which git ignores.
- `grafana/dashboard.py --datasource <uid>` prints the dashboard on a fixed
  data source, for Grafana's externally shared dashboards, which do not
  support variables.

## v0.1.0 (2026-12-22)

### Added

- Go module `github.com/MPins/lightning-observatory` with the
  `cmd/observatory` command.
- `observatory --version` prints the version and commit embedded by the Go
  toolchain.
- `internal/graph`: in-memory model of the public graph (nodes, channels,
  policies), the `Source` interface with snapshot and update stream, and a
  fake source in `graphtest` for tests.
- `internal/classify`: classifies a node as lnd, CLN, Eclair, LDK or
  unknown from its feature bits, then its own channel policies, then its
  color and alias, and reports the deciding layer, whether another layer
  disagrees, and all evidence.
- `internal/source/lnd`: graph source that reads lnd over gRPC
  (`DescribeGraph`, then `SubscribeChannelGraph`) with a readonly macaroon.
  The client is generated from `proto/lnrpc/lightning.proto`, a subset of
  lnd's, so the module does not depend on lnd.
- `observatory --lnd.host --lnd.tlscert --lnd.macaroon` loads the graph,
  follows its updates and logs its size.
- The graph is replaced by a fresh snapshot every hour
  (`--refresh-interval`), because lnd's stream does not report zombie
  channels and orphan nodes it prunes and may deliver notifications out of
  order. Updates that arrive during a refresh are replayed on the new
  graph, and a policy older than the stored one is dropped.
- When lnd's update stream ends (lnd restarted, network dropped), the
  observatory resubscribes, waiting from 1 second up to a minute between
  attempts, and replaces the graph with a snapshot taken after the new
  subscription, since updates sent while it was down are lost. It keeps
  serving the last graph meanwhile; `observatory_stream_disconnects_total`
  counts the drops.
- `observatory --help` describes the command with a usage line and an
  example; a missing `--lnd.tlscert` or `--lnd.macaroon` is reported by
  name, with the help, and exits with status 2.
- `/metrics` for Prometheus (`--metrics.listen`, default
  `localhost:9850`), recomputed from the graph on each scrape: nodes by
  implementation and classifier layer, classifier conflicts, capacity,
  feature bits by nodes and capacity, a histogram of `channel_update` ages,
  active nodes, disabled channel directions, nodes on default fees and
  `cltv_expiry_delta`, capacity of the top 10/50/100 nodes and the nodes
  holding half of it, channels and network capacity, `observatory_build_info`,
  and the observatory's own update, refresh-failure and last-refresh
  metrics. Every per-node capacity gives each end of a channel half of
  it, so live and zombie capacity add up to the network capacity. The text
  format is written by `internal/metrics`, with no Prometheus library.
- `regtest/check.sh` also compares `/metrics` with `lncli describegraph`
  and runs `promtool check metrics` on it.
- Reachability metrics: nodes and capacity announcing Tor only, clearnet
  only, both or no address.
- Node location from the DB-IP Lite files (`--geo.country`, `--geo.asn`,
  CSV or `.csv.gz`, read at startup; CC BY 4.0): nodes and capacity per
  country and per autonomous system (number and organization). A node
  with addresses in two countries or systems counts in each. No address
  is sent anywhere. Without the flags these metrics are left out.
- Zombies, by the rule Eclair and LDK prune with: a channel more than 2016
  blocks old with a direction that has no `channel_update` or one older
  than 14 days is a zombie channel, and a node whose channels are all
  zombies is a zombie node. lnd and CLN keep channels that never had a
  `channel_update`. Zombie nodes are left out of every node metric and
  zombie channels out of every live capacity, policy and update age
  metric; they are counted in `observatory_zombie_nodes`,
  `observatory_zombie_capacity_sats` (half of each zombie channel to each
  end's implementation) and `observatory_zombie_channels`. Channel and
  network capacity totals still count every channel. On mainnet in
  December 2026 this was 65% of the nodes, a third of the channels and 3%
  of the capacity, mostly channels that never had a `channel_update`.
- Prometheus alert rules in `prometheus/alerts.yml`, each comparing with
  a week earlier: active nodes down more than 10% (in total and per
  implementation), disabled channel directions up more than 5 points,
  network capacity changed more than 10%, update rate over 3 times or under
  a third; plus the observatory down and the graph not refreshed for 3
  hours. `prometheus/alerts_test.yml` tests each threshold with
  `promtool test rules`.
- `compose.yml` runs Alertmanager, which sends the alerts that fire and
  their resolution to a Telegram chat. The bot token and chat id are read
  from `alertmanager/secrets/`, which git ignores.
- Grafana dashboard `grafana/dashboards/observatory.json` on the new
  metrics: network totals, implementations (nodes, capacity, active nodes,
  classifier layers and conflicts, default fees), feature bits, gossip
  activity, concentration, reachability and location (crediting DB-IP),
  and the observatory's own health. The JSON is generated by
  `grafana/dashboard.py`.
- `compose.yml` starts Prometheus (`prometheus/prometheus.yml`: scrapes
  the observatory every minute, loads the alert rules, keeps 5 years) and
  Grafana with the data source and dashboard provisioned.
