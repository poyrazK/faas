#!/usr/bin/env python3
"""Aggregate saved deployment details or summaries without printing identifiers."""
from __future__ import annotations

import argparse
import datetime as dt
import json
import math
import statistics
import sys
from pathlib import Path

INTERVALS = ("time_to_ready_ms", "build_queue_ms", "build_execution_ms",
             "post_build_image_ms", "hosting_verification_ms")
STAGES = ("source_download", "dependency_restore", "image_build", "security_scan", "snapshot_prepare", "readiness")
CACHE = ("hit", "miss", "invalidated", "bypassed")
REASONS = {
    "hit": ("exact_match",),
    "bypassed": ("clean_rebuild",),
    "miss": ("entry_missing", "source_changed", "recipe_changed", "builder_unavailable",
             "cache_unavailable", "lease_failed", "reuse_unavailable"),
    "invalidated": ("entry_invalid", "source_maps_invalid", "builder_changed", "origin_unverified"),
}


def cache_evidence(dep):
    # Only closed, non-identifying labels enter the report.
    evidence = dep.get("build_cache")
    if not isinstance(evidence, dict):
        evidence = {}
    status = dep.get("build_cache_status", evidence.get("status"))
    status = status if status in CACHE else "unknown"
    reason = evidence.get("reason")
    if evidence.get("status") != status or reason not in REASONS.get(status, ()):
        return status, "unknown", "unknown"
    restored = evidence.get("dependencies_restored")
    if status in ("miss", "invalidated") and type(restored) is bool:
        return status, reason, "restored" if restored else "cold"
    return status, reason, "unknown"


def elapsed(start, end):
    """Read RFC 3339 timestamps on older receipts. Never estimate missing ends."""
    if not isinstance(start, str) or not isinstance(end, str):
        return None
    try:
        a, b = (dt.datetime.fromisoformat(v.replace("Z", "+00:00")) for v in (start, end))
        if a.tzinfo is None or b.tzinfo is None or a.year == 1 or b < a:
            return None
        return (b - a) // dt.timedelta(milliseconds=1)
    except (ValueError, OverflowError):
        return None


def milliseconds(value):
    return type(value) is int and value >= 0


def measurements(dep):
    timings = dep.get("timings") or {}
    values = {k: timings[k] for k in INTERVALS if milliseconds(timings.get(k))}
    stages = dep.get("stage_state") or {}
    if isinstance(stages, str):
        stages = json.loads(stages)
    for stage in stages.get("history") or []:
        name = stage.get("name")
        if stage.get("status") != "completed" or name not in STAGES:
            continue
        if name == "readiness" and "time_to_ready_ms" not in values:
            ready = elapsed(dep.get("created_at"), stage.get("ended_at"))
            if ready is not None:
                values["time_to_ready_ms"] = ready
        duration = stage.get("duration_ms")
        if milliseconds(duration):
            key = "stage_" + name + "_ms"
            values[key] = values.get(key, 0) + duration
    verification = stages.get("hosting_verification") or {}
    duration = elapsed(verification.get("started_at"), verification.get("completed_at"))
    if duration is not None:
        values.setdefault("hosting_verification_ms", duration)
    return values


def distribution(rows):
    result = {}
    for key in sorted({k for row in rows for k in row}):
        samples = sorted(row[key] for row in rows if key in row)
        result[key] = {"n": len(samples), "p50": statistics.median(samples),
                       "p95": samples[math.ceil(0.95 * len(samples)) - 1]}
    return result


def report(records):
    # Each deployment contributes once, even if both endpoints were captured.
    # A ready receipt wins over polling snapshots. Only completed intervals
    # enter the distributions for deployments that reached readiness.
    observations = {}
    for record in records:
        dep = record.get("deployment", record)
        identity = (dep.get("app_id"), dep.get("id"))
        if not all(isinstance(v, str) and v for v in identity):
            raise ValueError("missing deployment identity")
        values = measurements(dep)
        cache, reason, dependencies = cache_evidence(dep)
        status = dep.get("status")
        rank = ("time_to_ready_ms" in values, status in ("failed", "cancelled"),
                len(values), cache != "unknown", reason != "unknown", dependencies != "unknown")
        if identity not in observations or rank >= observations[identity][0]:
            observations[identity] = (rank, status, cache, reason, dependencies, values)
    groups = {}
    reasons = {}
    restores = {}
    ready = []
    outcomes = {"ready": 0, "failed": 0, "cancelled": 0, "other_or_incomplete": 0}
    for _, status, cache, reason, dependencies, values in observations.values():
        if "time_to_ready_ms" in values:
            ready.append(values)
            groups.setdefault(cache, []).append(values)
            if reason != "unknown":
                reasons.setdefault(reason, []).append(values)
            if dependencies != "unknown":
                restores.setdefault(dependencies, []).append(values)
            outcomes["ready"] += 1
        elif status in ("failed", "cancelled"):
            outcomes[status] += 1
        else:
            outcomes["other_or_incomplete"] += 1
    return {"deployments": len(observations), "outcomes": outcomes,
            "ready_intervals_ms": distribution(ready),
            "by_cache_reason": {key: distribution(rows) for key, rows in sorted(reasons.items())},
            "by_dependency_cache": {key: distribution(rows) for key, rows in sorted(restores.items())},
            "by_build_cache": {key: distribution(rows) for key, rows in sorted(groups.items())}}


def read_records(paths):
    for path in paths:
        data = json.load(sys.stdin) if path == "-" else json.loads(Path(path).read_text())
        yield from data if isinstance(data, list) else [data]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("paths", nargs="+", help="JSON object, array, or - for standard input")
    args = parser.parse_args()
    try:
        summary = report(read_records(args.paths))
    except (OSError, ValueError, AttributeError, TypeError):
        parser.error("expected readable deployment detail or summary JSON")
    if not summary["deployments"]:
        parser.error("no deployments in input")
    print(json.dumps(summary, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
