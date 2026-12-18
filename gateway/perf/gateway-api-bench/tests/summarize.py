#!/usr/bin/env python3
"""Summarize tests/throughput.sh results into one CSV and a Markdown table.

Usage: python3 -I tests/summarize.py results/<date> [more result dirs...]

Each run directory (one per LABEL) holds <gateway><path>-c<conns>-r<run>.json from fortio
and a matching .cpu.txt with `kubectl top --containers` samples. For each
(label, gateway, path, connections) it reports the median of the runs: requests per second,
p50/p90/p99 latency, the share of non-200 responses, and mean CPU (millicores) per
container while the runs were going.
"""
import csv
import json
import re
import statistics
import sys
from collections import defaultdict
from pathlib import Path

NAME = re.compile(r"^(?P<gw>[^_]+)(?P<path>_.*)?-c(?P<c>\d+)-r(?P<r>\d+)\.json$")


def percentile(d, p):
    for e in d.get("DurationHistogram", {}).get("Percentiles", []) or []:
        if abs(e["Percentile"] - p) < 1e-9:
            return e["Value"] * 1000.0
    return float("nan")


def cpu_by_container(path):
    """Mean millicores per container over the samples taken during one run."""
    per = defaultdict(list)
    if not path.exists():
        return {}
    for line in path.read_text().splitlines():
        parts = line.split()
        # <ts> <pod> <container> <cpu>m <mem>
        if len(parts) < 4 or not parts[3].endswith("m"):
            continue
        per[parts[2]].append(int(parts[3][:-1]))
    return {k: statistics.mean(v) for k, v in per.items() if v}


def proc_cores(path):
    """Cores used per process name between the start and end snapshots of one run.

    Lines: <start|end> <epoch_ms> <pod> <comm> <ticks>. Ticks are USER_HZ (100 on Linux).
    """
    if not path.exists():
        return {}
    snap = {"start": {}, "end": {}}
    when = {"start": None, "end": None}
    for line in path.read_text().splitlines():
        parts = line.split()
        if len(parts) != 5 or parts[0] not in snap:
            continue
        phase, ts, pod, comm, ticks = parts
        snap[phase][(pod, comm)] = int(ticks)
        when[phase] = int(ts)
    if when["start"] is None or when["end"] is None or when["end"] <= when["start"]:
        return {}
    secs = (when["end"] - when["start"]) / 1000.0
    out = defaultdict(float)
    for key, end in snap["end"].items():
        start = snap["start"].get(key)
        if start is not None and end >= start:
            out[key[1]] += (end - start) / 100.0 / secs
    return dict(out)


def pod_cores(path):
    """Cores used per pod (name with the replica-set hash dropped) during one run.

    Lines: <start|end> <epoch_ms> <pod> <usage_usec>, from the pod's cgroup cpu.stat.
    """
    if not path.exists():
        return {}
    snap = {"start": {}, "end": {}}
    when = {"start": None, "end": None}
    for line in path.read_text().splitlines():
        parts = line.split()
        if len(parts) != 4 or parts[0] not in snap or not parts[3].isdigit():
            continue
        phase, ts, pod, usec = parts
        snap[phase][pod] = int(usec)
        when[phase] = int(ts)
    if when["start"] is None or when["end"] is None or when["end"] <= when["start"]:
        return {}
    secs = (when["end"] - when["start"]) / 1000.0
    out = defaultdict(float)
    for pod, end in snap["end"].items():
        start = snap["start"].get(pod)
        if start is not None and end >= start:
            out[re.sub(r"-[0-9a-f]{8,10}-[0-9a-z]{5}$", "", pod)] += (end - start) / 1e6 / secs
    return dict(out)


def main(dirs):
    groups = defaultdict(list)
    for top in map(Path, dirs):
        for f in sorted(top.rglob("*.json")):
            m = NAME.match(f.name)
            if not m:
                continue
            d = json.loads(f.read_text())
            codes = {str(k): v for k, v in (d.get("RetCodes") or {}).items()}
            total = sum(codes.values()) or 1
            key = (f.parent.name, m["gw"], (m["path"] or "_").replace("_", "/"), int(m["c"]))
            groups[key].append({
                "rps": d.get("ActualQPS", 0.0),
                "p50": percentile(d, 50), "p90": percentile(d, 90), "p99": percentile(d, 99),
                "err": 1.0 - codes.get("200", 0) / total,
                "cpu": cpu_by_container(f.with_suffix(".cpu.txt")),
                "proc": proc_cores(f.with_suffix(".proc.txt")),
                "pod": pod_cores(f.with_suffix(".pod.txt")),
            })

    rows = []
    for (label, gw, path, c), runs in sorted(groups.items()):
        containers = sorted({k for r in runs for k in r["cpu"]})
        row = {
            "label": label, "gateway": gw, "path": path, "connections": c, "runs": len(runs),
            "rps_median": round(statistics.median(r["rps"] for r in runs)),
            "rps_min": round(min(r["rps"] for r in runs)),
            "rps_max": round(max(r["rps"] for r in runs)),
            "p50_ms": round(statistics.median(r["p50"] for r in runs), 2),
            "p90_ms": round(statistics.median(r["p90"] for r in runs), 2),
            "p99_ms": round(statistics.median(r["p99"] for r in runs), 2),
            "non200_pct": round(100 * max(r["err"] for r in runs), 3),
            "cpu_m": "; ".join(
                f"{k}={round(statistics.mean(r['cpu'].get(k, 0) for r in runs))}" for k in containers),
            "pod_cores": "; ".join(
                f"{k}={statistics.mean(r['pod'].get(k, 0.0) for r in runs):.2f}"
                for k in sorted({k for r in runs for k in r["pod"]})),
            "proc_cores": "; ".join(
                f"{k}={statistics.mean(r['proc'].get(k, 0.0) for r in runs):.2f}"
                for k in sorted({k for r in runs for k in r["proc"]})
                if k in ("envoy", "policy-engine") or statistics.mean(r["proc"].get(k, 0.0) for r in runs) >= 0.05),
        }
        rows.append(row)

    if not rows:
        sys.exit("no results found")
    out = Path(dirs[0]) / "summary.csv"
    with out.open("w", newline="") as fh:
        w = csv.DictWriter(fh, fieldnames=list(rows[0].keys()))
        w.writeheader()
        w.writerows(rows)

    print("| Label | Gateway | Path | Conns | RPS (median, min-max) | p50 ms | p99 ms | non-200 % | Cores by pod | Cores by process |")
    print("|---|---|---|---|---|---|---|---|---|---|")
    for r in rows:
        print(f"| {r['label']} | {r['gateway']} | {r['path']} | {r['connections']} | "
              f"{r['rps_median']:,} ({r['rps_min']:,}-{r['rps_max']:,}) | {r['p50_ms']} | {r['p99_ms']} | "
              f"{r['non200_pct']} | {r['pod_cores']} | {r['proc_cores']} |")
    print(f"\nCSV: {out}")


if __name__ == "__main__":
    main(sys.argv[1:] or sys.exit(__doc__))
