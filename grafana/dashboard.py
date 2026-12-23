#!/usr/bin/env python3
"""Generate the Grafana dashboard, grafana/dashboards/observatory.json.

The JSON is not edited by hand: change this file, then run

    python3 grafana/dashboard.py

and commit both. Standard library only.

Grafana's externally shared (public) dashboards do not support variables,
so for Grafana Cloud the data source is fixed instead of chosen:

    python3 grafana/dashboard.py --datasource <uid> > observatory-cloud.json

prints the dashboard on that data source without touching the file above.
"""
import argparse
import json
import pathlib
import sys

args = argparse.ArgumentParser(description=__doc__.splitlines()[0])
args.add_argument("--datasource", metavar="UID",
                  help="fix the Prometheus data source and print the dashboard")
args = args.parse_args()

DS = {"type": "prometheus", "uid": args.datasource or "${datasource}"}
# "locale" groups thousands the way the browser's language does (10.957 in
# pt-BR, 10,957 in en). It takes no suffix, so BTC goes in the panel title.
COUNT = "locale"
BTC = COUNT
panels = []
y = 0
pid = 0


def nid():
    global pid
    pid += 1
    return pid


def row(title):
    global y
    panels.append({"type": "row", "title": title, "id": nid(), "collapsed": False,
                   "gridPos": {"h": 1, "w": 24, "x": 0, "y": y}, "panels": []})
    y += 1


def tgt(expr, legend="", instant=False, fmt=None, ref="A"):
    t = {"datasource": DS, "expr": expr, "legendFormat": legend or "__auto", "refId": ref}
    if instant:
        t["instant"] = True
        t["range"] = False
    if fmt:
        t["format"] = fmt
    return t


def place(panels_in_row, h):
    """Lay out (panel, width) pairs left to right, wrapping at 24."""
    global y
    x = 0
    for p, w in panels_in_row:
        if x + w > 24:
            x = 0
            y += h
        p["gridPos"] = {"h": h, "w": w, "x": x, "y": y}
        p["id"] = nid()
        panels.append(p)
        x += w
    y += h


def base(kind, title, desc, targets, unit=None, decimals=None, extra=None):
    p = {"type": kind, "title": title, "description": desc, "datasource": DS,
         "targets": [dict(t, refId=chr(65 + i)) for i, t in enumerate(targets)],
         "fieldConfig": {"defaults": {}, "overrides": []}, "options": {}}
    d = p["fieldConfig"]["defaults"]
    if unit is None and kind in ("stat", "timeseries", "bargauge", "piechart"):
        unit = COUNT
    if unit:
        d["unit"] = unit
    if decimals is not None:
        d["decimals"] = decimals
    if extra:
        extra(p)
    return p


def stat(title, desc, expr, unit=None, decimals=None, thresholds=None, mappings=None, text_mode="value"):
    def ex(p):
        p["options"] = {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
                        "colorMode": "value", "graphMode": "area", "textMode": text_mode,
                        "justifyMode": "auto", "orientation": "auto"}
        d = p["fieldConfig"]["defaults"]
        # The sparkline starts at zero, so a change of a few nodes in
        # thousands stays a flat line instead of filling the panel.
        d["min"] = 0
        d["color"] = {"mode": "thresholds"}
        d["thresholds"] = {"mode": "absolute", "steps": thresholds or [{"color": "blue", "value": None}]}
        if mappings:
            d["mappings"] = mappings
    return base("stat", title, desc, [tgt(expr)], unit, decimals, ex)


def ts(title, desc, targets, unit=None, decimals=None, stack=False, minzero=True):
    def ex(p):
        d = p["fieldConfig"]["defaults"]
        d["custom"] = {"drawStyle": "line", "lineWidth": 2, "fillOpacity": 30 if stack else 10,
                       "showPoints": "never", "spanNulls": False,
                       "stacking": {"mode": "normal" if stack else "none", "group": "A"}}
        if minzero:
            d["min"] = 0
        if unit == "percentunit":
            d["max"] = 1
        d["color"] = {"mode": "palette-classic"}
        p["options"] = {"legend": {"displayMode": "list", "placement": "bottom", "showLegend": True},
                        "tooltip": {"mode": "multi", "sort": "desc"}}
    return base("timeseries", title, desc, targets, unit, decimals, ex)


def bars(title, desc, targets, unit=None, decimals=None):
    def ex(p):
        p["options"] = {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
                        "orientation": "horizontal", "displayMode": "basic", "showUnfilled": True,
                        "valueMode": "color", "namePlacement": "left", "sizing": "auto"}
        d = p["fieldConfig"]["defaults"]
        d["color"] = {"mode": "continuous-BlPu"}
        d["min"] = 0
    return base("bargauge", title, desc, targets, unit, decimals, ex)


def pie(title, desc, targets):
    def ex(p):
        p["options"] = {"reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
                        "pieType": "donut", "displayLabels": ["percent"],
                        "legend": {"displayMode": "table", "placement": "right", "showLegend": True,
                                   "values": ["value", "percent"]},
                        "tooltip": {"mode": "single"}}
        p["fieldConfig"]["defaults"]["color"] = {"mode": "palette-classic"}
    return base("piechart", title, desc, targets, None, 0, ex)


BY_IMPL = "sum by (implementation) (observatory_nodes)"

# Shared dashboards leave out the dashboard links, so the header says
# where the source is.
place([
    ({"type": "text", "title": "", "datasource": DS,
      "options": {"mode": "markdown", "content":
                  "The public Lightning graph as one lnd node sees it. Source code, how each "
                  "number is computed, and how to run your own: "
                  "[github.com/MPins/lightning-observatory]"
                  "(https://github.com/MPins/lightning-observatory)."}}, 24),
], 2)

# --- Network -----------------------------------------------------------
row("Network")
ZOMBIE = ("a zombie channel is one Eclair and LDK would prune: more than 2016 blocks "
          "old, with a direction that has no channel_update or one older than 14 days; "
          "a zombie node has only zombie channels")
# Three blocks: the whole graph, its zombies and the rest. Channels and
# capacity count each channel once, so zombie plus live is the graph.
def block(title, desc, nodes, channels, sats):
    p = stat(title, desc, nodes, decimals=0, text_mode="value_and_name")
    p["targets"] = [dict(tgt(e, legend=n), refId=chr(65 + i)) for i, (n, e) in
                    enumerate([("nodes", nodes), ("channels", channels), ("capacity (BTC)", sats + " / 1e8")])]
    p["options"]["graphMode"] = "none"
    return p


place([
    (block("Graph", "Every node and channel in the graph. Channels and capacity count each channel once.",
           "sum(observatory_nodes) + sum(observatory_zombie_nodes)",
           "observatory_channels", "observatory_network_capacity_sats"), 8),
    (block("Zombies", f"Zombie nodes, left out of every other node panel ({ZOMBIE}), "
           "the zombie channels, and their capacity.",
           "sum(observatory_zombie_nodes)",
           "observatory_zombie_channels", "sum(observatory_zombie_capacity_sats)"), 8),
    (block("Live", "Nodes that are not zombies, which every other node panel counts, "
           "the live channels, and the live nodes' capacity (half of each live channel). "
           "Zombies plus live is the graph.",
           "sum(observatory_nodes)",
           "observatory_channels - observatory_zombie_channels",
           "sum(observatory_capacity_sats)"), 8),
    (stat("Active nodes",
          "Live nodes with a channel_update within their implementation's refresh interval "
          "(lnd 25 h, Eclair 10 d + 1 h, CLN 13 d + 1 h, LDK and unknown 14 d).",
          "sum(observatory_active_nodes)", decimals=0), 8),
    (stat("Top 10 nodes' share of capacity",
          "Capacity of the 10 largest live nodes divided by the live capacity "
          "(each end of a channel gets half of it in both numbers).",
          'observatory_top_nodes_capacity_sats{top="10"} / scalar(sum(observatory_capacity_sats))',
          "percentunit", 1), 8),
    (stat("Nodes holding half the capacity",
          "Fewest live nodes whose summed capacity reaches half of the live total.",
          "observatory_nodes_holding_half_capacity", decimals=0), 8),
], 4)

# --- Implementations ---------------------------------------------------
row("Implementations")
place([
    (ts("Nodes by implementation", "Classifier result for every node in the graph, zombies left out.",
        [tgt(BY_IMPL, "{{implementation}}")], decimals=0), 16),
    (pie("Node share", "Latest share of nodes by implementation.",
         [tgt(BY_IMPL, "{{implementation}}", instant=True)]), 8),
    (ts("Capacity by implementation (BTC)",
        "Capacity of each implementation's live nodes. Each end of a channel gets half of it, "
        "so a channel between two implementations is split between them.",
        [tgt("observatory_capacity_sats / 1e8", "{{implementation}}")], BTC, 0), 16),
    (pie("Capacity share (BTC)",
         "Latest share of the live capacity by implementation. Each end of a channel gets "
         "half of it.",
         [tgt("observatory_capacity_sats / 1e8", "{{implementation}}", instant=True)]), 8),
    (ts("Active nodes by implementation",
        "Nodes with a recent channel_update, measured against each implementation's refresh interval.",
        [tgt("observatory_active_nodes", "{{implementation}}")], decimals=0), 16),
    (pie("Active node share", "Latest share of active nodes by implementation.",
         [tgt("observatory_active_nodes", "{{implementation}}", instant=True)]), 8),
    (bars("Classifier layer",
          "Which layer decided each node: feature bits, channel policy, or announcement "
          "(color and alias). \"none\" is unknown.",
          [tgt("sort_desc(sum by (implementation, layer) (observatory_nodes))",
               "{{implementation}} · {{layer}}", instant=True)], decimals=0), 8),
    (ts("Classifier conflicts",
        "Nodes where another layer pointed to a different implementation than the one chosen. "
        "A rise usually means an implementation changed its defaults.",
        [tgt("observatory_classifier_conflicts", "{{implementation}}")], decimals=0), 8),
    (ts("Nodes on default fee policy",
        "Share of each implementation's nodes whose own channel policies all use that "
        "implementation's default CLTV delta and fee rate.",
        [tgt("observatory_default_config_nodes / on (implementation) " + BY_IMPL,
             "{{implementation}}")], "percentunit", 0), 8),
], 8)

# --- Feature bits ------------------------------------------------------
row("Feature bits")
# One query returns, per bit, the node count of each implementation and of
# all of them ("<impl>_n") and its share of that implementation's live
# nodes in percent, to one decimal ("<impl>_pct").
FEAT = "sum by (bit, implementation) (observatory_feature_nodes)"
FEAT_ALL = "sum by (bit) (observatory_feature_nodes)"
FEAT_EXPR = " or ".join([
    f'label_replace({FEAT}, "implementation", "${{1}}_n", "implementation", "(.*)")',
    f'label_replace(round(1000 * {FEAT} / on (implementation) group_left {BY_IMPL}) / 10, '
    '"implementation", "${1}_pct", "implementation", "(.*)")',
    f'label_replace({FEAT_ALL}, "implementation", "all_n", "", "")',
    f'label_replace(round(1000 * {FEAT_ALL} / scalar(sum(observatory_nodes))) / 10, '
    '"implementation", "all_pct", "", "")',
])
FEAT_COLS = ["all", "lnd", "cln", "eclair", "ldk", "unknown"]

place([
    # Prometheus returns the bits in no useful order, and a string sort puts
    # "11" before "5": convert the bit to a number and sort on it.
    (dict(base("table", "Feature bits by implementation",
               "Nodes announcing each bit (even or odd): all of them, then by the implementation "
               "the classifier gave the node. In parentheses, their share of all live nodes or "
               "of that implementation's live nodes.",
               [tgt(FEAT_EXPR, instant=True, fmt="table")]),
          transformations=[
              {"id": "groupingToMatrix",
               "options": {"rowField": "bit", "columnField": "implementation",
                           "valueField": "Value", "emptyValue": "null"}},
              {"id": "convertFieldType", "options": {"conversions": [
                  {"targetField": "bit\\implementation", "destinationType": "number"}]}},
              {"id": "sortBy", "options": {"sort": [{"field": "bit\\implementation"}]}},
              # Back to text once sorted: Grafana's regex mappings, which
              # name the unknown bits, only match strings.
              {"id": "convertFieldType", "options": {"conversions": [
                  {"targetField": "bit\\implementation", "destinationType": "string"}]}},
              # As text the shares keep the one decimal the query rounded
              # to; as numbers Grafana would show 0.2 as "0.200".
              {"id": "convertFieldType", "options": {"conversions": [
                  {"targetField": f"{c}_pct", "destinationType": "string"} for c in FEAT_COLS]}},
          ] + [
              # "count (share%)". A bit no node of the column announces
              # gives " (null%)", which a value mapping blanks.
              {"id": "calculateField", "options": {
                  "mode": "template", "alias": c,
                  "template": {"template": f"${{__data.fields.{c}_n}} (${{__data.fields.{c}_pct}}%)"}}}
              for c in FEAT_COLS
          ] + [
              {"id": "organize", "options": {
                  "excludeByName": {f"{c}_{k}": True for c in FEAT_COLS for k in ("n", "pct")},
                  "renameByName": {"bit\\implementation": "bit"},
                  "indexByName": {"bit\\implementation": 0,
                                  **{c: i + 1 for i, c in enumerate(FEAT_COLS)}}}}],
          options={"showHeader": True, "cellHeight": "sm"}), 24),
], 10)

# --- Gossip activity ---------------------------------------------------
row("Gossip activity")
AGE = "observatory_channel_update_age_seconds"
place([
    # Prometheus 3 stores classic histogram "le" values in float form.
    (bars("Channel updates by age",
          "Share of channel directions whose latest channel_update is newer than each age.",
          [tgt(f'sum({AGE}_bucket{{le="{le}"}}) / sum({AGE}_count)', lg, instant=True)
           for le, lg in [("3600.0", "≤ 1 hour"), ("86400.0", "≤ 1 day"),
                          ("604800.0", "≤ 7 days"), ("1.2096e+06", "≤ 14 days")]],
          "percentunit", 1), 8),
    (ts("Disabled channel directions",
        "Share of channel directions whose latest channel_update has the disable bit set.",
        [tgt('sum(observatory_channel_policies{disabled="true"}) / sum(observatory_channel_policies)',
             "disabled")], "percentunit", 1), 8),
    (ts("Graph updates", "Updates received from lnd's graph stream, per minute.",
        [tgt("sum by (type) (rate(observatory_updates_total[$__rate_interval])) * 60", "{{type}}")],
        decimals=1), 8),
], 8)

# --- Concentration -----------------------------------------------------
row("Concentration")
place([
    (ts("Capacity share of the largest nodes",
        "Capacity of the top N nodes divided by the summed node capacity.",
        [tgt("observatory_top_nodes_capacity_sats / scalar(sum(observatory_capacity_sats))",
             "top {{top}}")], "percentunit", 0), 12),
    (ts("Nodes holding half the capacity",
        "Fewest nodes whose summed capacity reaches half of the total. Lower means more concentrated.",
        [tgt("observatory_nodes_holding_half_capacity", "nodes")], decimals=0), 12),
], 8)

# --- Reachability and location -----------------------------------------
row("Reachability and location")
place([
    (pie("Reachability", "Nodes by the address types they announce.",
         [tgt("observatory_reachability_nodes", "{{network}}", instant=True)]), 8),
    (ts("Capacity by reachability (BTC)", "Capacity of the nodes announcing each address type.",
        [tgt("observatory_reachability_capacity_sats / 1e8", "{{network}}")], BTC, 0), 16),
    (bars("Countries by nodes",
          "A node with addresses in two countries counts in both. ZZ: address not in the database.",
          [tgt("topk(15, observatory_country_nodes)", "{{country}}", instant=True)], decimals=0), 6),
    (bars("Countries by capacity (BTC)", "Capacity of the nodes with an address in each country.",
          [tgt("topk(15, observatory_country_capacity_sats) / 1e8", "{{country}}", instant=True)],
          BTC, 0), 6),
    (bars("Networks (ASN) by nodes", "A node with addresses in two networks counts in both.",
          [tgt("topk(15, observatory_asn_nodes)", "{{as_org}} (AS{{asn}})", instant=True)],
          decimals=0), 6),
    (bars("Networks (ASN) by capacity (BTC)", "Capacity of the nodes with an address in each network.",
          [tgt("topk(15, observatory_asn_capacity_sats) / 1e8", "{{as_org}} (AS{{asn}})",
               instant=True)], BTC, 0), 6),
], 10)
place([
    ({"type": "text", "title": "", "datasource": DS,
      "options": {"mode": "markdown", "content":
                  "IP geolocation by [DB-IP](https://db-ip.com), licensed under "
                  "[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). "
                  "The country and network panels stay empty unless the observatory runs "
                  "with `--geo.country` and `--geo.asn`. Tor-only nodes have no location."}}, 24),
], 2)

# --- Observatory -------------------------------------------------------
row("Observatory")
place([
    (stat("Scrape", "Whether Prometheus reached the observatory's /metrics on its last try.",
          'up{job="observatory"}',
          thresholds=[{"color": "red", "value": None}, {"color": "green", "value": 1}],
          mappings=[{"type": "value", "options": {"0": {"text": "down"}, "1": {"text": "up"}}}]), 6),
    (stat("Since last snapshot", "Time since the graph was last rebuilt from a full snapshot "
          "(hourly by default; the ObservatoryGraphStale alert fires after 3 h).",
          "time() - observatory_last_refresh_timestamp_seconds", "s", 0,
          thresholds=[{"color": "green", "value": None}, {"color": "red", "value": 10800}]), 6),
    (stat("Snapshot failures", "Periodic snapshots that failed since the observatory started; "
          "the graph was kept.",
          "observatory_refresh_failures_total", decimals=0,
          thresholds=[{"color": "green", "value": None}, {"color": "orange", "value": 1}]), 6),
    (stat("Version", "Version of the running observatory.", "observatory_build_info",
          text_mode="name"), 6),
], 4)
# The Version stat shows the series name, so give it the version label.
panels[-1]["targets"][0]["legendFormat"] = "{{version}}"
# Only the build running now: over a range, every build since a restart
# would show.
panels[-1]["targets"][0]["instant"] = True
# Auto size shrinks a long pseudo-version until it is unreadable.
panels[-1]["options"]["graphMode"] = "none"
panels[-1]["options"]["text"] = {"valueSize": 18}
panels[-1]["options"]["wideLayout"] = False
# Time since the last snapshot is a sawtooth that hides the number.
panels[-3]["options"]["graphMode"] = "none"

# Feature names from the table in docs/fingerprints.md (BOLT 9 plus the
# implementation-specific bits) and, for bits outside it, from where lnd
# (lnwire/features.go), CLN (common/features.h), Eclair (Features.scala) and
# LDK (lightning-types/src/features.rs) define them; both bits of a pair
# share a name. BOLT 9: the even bit means required, the odd bit optional.
FEATURES = {0: "data_loss_protect", 4: "upfront_shutdown_script", 6: "gossip_queries",
            8: "var_onion_optin", 10: "gossip_queries_ex", 12: "static_remotekey",
            14: "payment_secret", 16: "basic_mpp", 18: "large_channels",
            22: "anchors_zero_fee_htlc_tx", 24: "route_blinding", 26: "shutdown_anysegwit",
            28: "dual_fund", 30: "amp", 34: "quiesce", 36: "attribution_data",
            38: "onion_messages", 42: "provide_storage", 44: "channel_type",
            46: "scid_alias", 50: "zeroconf", 54: "keysend", 60: "simple_close",
            62: "splice", 80: "simple_taproot", 260: "experimental_accountability",
            2022: "script_enforced_lease",
            20: "anchor_outputs, deprecated", 40: "zero_fee_commitments",
            66: "onion_messages_only_channels", 104: "shutdown_wrong_funding",
            140: "zero_fee_commitments_staging", 148: "trampoline_payment_prototype",
            152: "async_payment_prototype / htlc_hold", 154: "splice_prototype",
            160: "rbf_coop_close_staging", 180: "simple_taproot_staging",
            258: "dns_resolver", 728: "lsps", 2024: "simple_taproot_overlay"}
for p in panels:
    if p.get("title") == "Feature bits by implementation":
        p["fieldConfig"]["overrides"].append({
            "matcher": {"id": "byName", "options": "bit"},
            "properties": [
                {"id": "mappings", "value": [{"type": "value", "options": {
                    str(b): {"text": f"{b} · {name} ({'optional' if b % 2 else 'required'})",
                             "index": i}
                    for i, (b, name) in enumerate(
                        (bit + odd, n) for bit, n in FEATURES.items() for odd in (0, 1))}}] +
                    # Bits outside FEATURES: Grafana tries the mappings in
                    # order, so these only catch what the table above misses.
                    # They need the bit as text (see the transformations).
                    [{"type": "regex", "options": {"pattern": f"^([0-9]*[{d}])$", "result": {
                        "text": f"$1 · unknown feature bit ({kind})", "index": 1000 + i}}}
                     for i, (d, kind) in enumerate([("13579", "optional"), ("02468", "required")])]},
                {"id": "custom.align", "value": "left"},
                {"id": "custom.width", "value": 380}]})

# One color per implementation in every panel split by implementation.
IMPL_COLORS = {"lnd": "blue", "cln": "yellow", "eclair": "green", "ldk": "purple",
               "unknown": "text"}
for p in panels:
    if any(t.get("legendFormat") == "{{implementation}}" for t in p.get("targets", [])):
        p["fieldConfig"]["overrides"] = [
            {"matcher": {"id": "byName", "options": impl},
             "properties": [{"id": "color", "value": {"mode": "fixed", "fixedColor": c}}]}
            for impl, c in IMPL_COLORS.items()]

# The feature table has one column per implementation: color its text.
# Grafana cannot color a table header, so the header gets a colored dot.
IMPL_DOTS = {"lnd": "🔵", "cln": "🟡", "eclair": "🟢", "ldk": "🟣", "unknown": "⚪"}
for p in panels:
    if p.get("title") == "Feature bits by implementation":
        blank = {"id": "mappings", "value": [
            {"type": "value", "options": {" (%)": {"text": " ", "index": 0},
                                          " (null%)": {"text": " ", "index": 1}}}]}
        p["fieldConfig"]["overrides"] += [
            {"matcher": {"id": "byName", "options": impl},
             "properties": [{"id": "color", "value": {"mode": "fixed", "fixedColor": c}},
                            {"id": "custom.cellOptions", "value": {"type": "color-text"}},
                            {"id": "custom.align", "value": "right"},
                            blank,
                            {"id": "displayName", "value": f"{IMPL_DOTS[impl]} {impl}"}]}
            for impl, c in IMPL_COLORS.items()] + [
            {"matcher": {"id": "byName", "options": "all"},
             "properties": [{"id": "custom.align", "value": "right"}, blank]}]

dash = {
    "title": "Lightning Observatory",
    "uid": "lightning-observatory",
    "description": "Public Lightning graph as seen by the observatory: implementations, "
                   "feature bits, gossip activity, concentration and location.",
    "tags": ["lightning"],
    "timezone": "browser",
    "editable": True,
    "graphTooltip": 1,
    "refresh": "1m",
    "time": {"from": "now-24h", "to": "now"},
    "schemaVersion": 41,
    "version": 1,
    "links": [{"title": "Source", "type": "link", "targetBlank": True,
               "url": "https://github.com/MPins/lightning-observatory"}],
    "templating": {"list": [{
        "name": "datasource", "label": "Data source", "type": "datasource",
        "query": "prometheus", "current": {}, "hide": 0, "refresh": 1,
        "regex": "", "includeAll": False, "multi": False, "options": []}]},
    "annotations": {"list": []},
    "panels": panels,
}
if args.datasource:
    dash["templating"] = {"list": []}
    json.dump(dash, sys.stdout, indent=2, ensure_ascii=False)
    sys.stdout.write("\n")
else:
    out = pathlib.Path(__file__).parent / "dashboards" / "observatory.json"
    with open(out, "w") as f:
        json.dump(dash, f, indent=2, ensure_ascii=False)
        f.write("\n")
