#!/usr/bin/env python3
"""Measure image deployments from pending to live in saved Gregale daemon logs."""
import argparse
from collections import defaultdict
from datetime import datetime, timedelta
import json
import math
from pathlib import Path
import re
import statistics


VM_TIMING = re.compile(
    r"^\s*\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} INFO "
    r"(vmm: snapshot capture timing|vmm: cold boot readiness) (.+)$"
)
CAPTURE_PHASES = ("create_ms", "freeze_drive_ms", "export_mem_ms", "publish_vmstate_ms",
                  "publish_mem_ms", "publish_drive_ms", "publish_mem_drive_ms")


def vm_text_record(line):
    # The native harness mixes JSON daemon logs with Go's default slog text.
    # Text timestamps lack a timezone. Join by explicit IDs only.
    match = VM_TIMING.match(line)
    if not match:
        return None
    event = {"msg": match[1]}
    for token in match[2].split():
        key, sep, value = token.partition("=")
        if not sep or key in event:
            return None
        if key.endswith(("_ms", "_bytes")) and re.fullmatch(r"[0-9]{1,15}", value):
            value = int(value)
        event[key] = value
    return event


def records(paths):
    for path in paths:
        with Path(path).open(encoding="utf-8", errors="replace") as stream:
            for line in stream:
                try:
                    event = json.loads(line)
                except ValueError:
                    event = vm_text_record(line)
                if isinstance(event, dict):
                    yield event


def identifier(value):
    return isinstance(value, str) and bool(value.strip())


def collect(events):
    deployments = defaultdict(dict)
    instances = defaultdict(dict)
    owners = defaultdict(set)
    for event in events:
        msg = event.get("msg")
        key = event.get("deployment")
        index = deployments
        if msg == "deployment_changed":
            try:
                payload = json.loads(event.get("payload", ""))
            except (TypeError, ValueError):
                continue
            if not isinstance(payload, dict):
                continue
            key = payload.get("deployment_id")
            stage = payload.get("status")
            if stage not in ("pending", "live") or (stage == "pending" and payload.get("kind") != "image"):
                continue
            event = {"time": event.get("time"), "app": payload.get("app_id")}
        elif msg == "imaged: image preparation timing":
            stage = "image"
        elif msg == "sched: primed init snapshot":
            stage = "prime"
        elif msg in ("wake ok", "park: capture timing", "vmm: cold boot readiness", "vmm: snapshot capture timing"):
            index = instances
            key = event.get("instance")
            stage = {"wake ok": "wake", "park: capture timing": "capture",
                     "vmm: cold boot readiness": "readiness", "vmm: snapshot capture timing": "phases"}[msg]
        else:
            continue
        if identifier(key):
            # The harness dumps the same logs twice. Collapse exact duplicates
            # and reject conflicting records instead of guessing which won.
            group = index[key]
            if group.setdefault(stage, event) != event:
                group[stage] = None
            if (stage in ("prime", "readiness") and identifier(event.get("deployment"))
                    and identifier(event.get("instance"))):
                owners[event["instance"]].add(event["deployment"])
    # gRPC guests can skip the scheduler's HTTP priming burst. The new
    # readiness record can identify their VM without relying on log order.
    for instance, keys in owners.items():
        if len(keys) == 1:
            key = next(iter(keys))
            if key in deployments:
                deployments[key].setdefault("instances", []).append(instances[instance])
    return deployments


def timestamp(event):
    if not event or not isinstance(event.get("time"), str):
        return None
    try:
        value = datetime.fromisoformat(event["time"].replace("Z", "+00:00"))
    except (ValueError, OverflowError):
        return None
    return value if value.tzinfo else None


def duration(value):
    return type(value) is int and value >= 0


def capture_phases(event, deployment_id):
    if not event or not isinstance(event.get("key"), str):
        return {}
    parts = event["key"].split("/")
    if (len(parts) != 6 or parts[:3] != ["snap", deployment_id, "captures"]
            or not parts[3] or parts[4:] != ["v2", "mem"]):
        return {}
    total = event.get("total_ms")
    if not duration(total):
        return {}
    fields = {"snapshot_" + field: event[field] for field in CAPTURE_PHASES
              if duration(event.get(field)) and event[field] <= total}
    mode = event.get("create_mode")
    if "snapshot_create_ms" in fields and mode in ("full", "sparse_init", "full_retry"):
        fields["create_mode"] = mode
        for key in ("mem_bytes", "create_allocated_bytes"):
            if type(event.get(key)) is int and event[key] > 0:
                fields[key] = event[key]
    return fields


def measurements(deployment_id, deployment):
    pending, live = deployment.get("pending"), deployment.get("live")
    start, end = timestamp(pending), timestamp(live)
    if (not start or not end or start > end or not identifier(pending["app"])
            or pending["app"] != live["app"]):
        return
    ms = timedelta(milliseconds=1)
    row = {"pending_to_live_ms": (end - start) // ms}
    image = deployment.get("image")
    prepared = timestamp(image)
    if prepared and start <= prepared <= end and duration(image.get("total_ms")):
        row["image_preparation_ms"] = image["total_ms"]
        # A recovered checkpoint may have no layer work in this attempt.
        # Its remaining base time is not comparable to a fresh assembly.
        if image.get("resumed_at") == "preparing":
            for phase in ("layer_ms", "runtime_base_ms"):
                if duration(image.get(phase)) and image[phase] <= image["total_ms"]:
                    row["image_" + phase] = image[phase]
            parallel = image.get("runtime_base_parallel")
            if "image_layer_ms" in row and "image_runtime_base_ms" in row:
                if parallel is False:
                    row["base_preparation"] = "serial"
                elif (parallel is True and duration(image.get("runtime_base_stage_ms"))
                      and image["runtime_base_stage_ms"] <= image["total_ms"]):
                    row["base_preparation"] = "parallel"
                    row["image_runtime_base_stage_ms"] = image["runtime_base_stage_ms"]

    # Select only a single observed cold boot inside this deployment.
    boots = []
    for instance in deployment.get("instances", []):
        wake = instance.get("wake")
        at = timestamp(wake)
        if at and start <= at <= end and wake.get("method") == "cold_boot":
            boots.append((instance, wake, at))
    if len(boots) != 1 or ("prime" in deployment and not deployment["prime"]):
        return row
    instance, wake, at = boots[0]
    prime = deployment.get("prime")
    primed = timestamp(prime)
    if prime and (prime.get("instance") != wake["instance"] or not primed or not at <= primed <= end):
        return row
    ready = instance.get("readiness")
    ready_at = timestamp(ready)
    linked = (ready and ready.get("wake_id") == wake.get("wake_id") and
              ((ready_at and start <= ready_at <= at) or
               ("time" not in ready and identifier(wake.get("wake_id")) and ready.get("deployment") == deployment_id)))
    if not prime and not linked:
        return row
    if (not duration(wake.get("cold_boot_ms")) or not duration(wake.get("total_ms"))
            or wake["cold_boot_ms"] > wake["total_ms"]):
        return row
    row["initial_wake_ms"] = wake["total_ms"]
    row["cold_boot_ms"] = wake["cold_boot_ms"]

    if linked:
        for field in ("pre_ready_ms", "wait_ready_ms"):
            if duration(ready.get(field)) and ready[field] <= row["cold_boot_ms"]:
                row[field] = ready[field]

    # vmmd only logs failed or slow parks. Missing capture times must not
    # select the slowest deployments into the overall latency distribution.
    capture = instance.get("capture")
    captured = timestamp(capture)
    lower = primed or at
    if "capture" in instance:
        # A failed or conflicting park cannot establish which capture went
        # live, even if the VMM logged successful creation before it failed.
        if (not captured or not lower <= captured <= end or capture.get("last_phase") != "publish"
                or "err" not in capture or capture["err"] is not None):
            return row
        if duration(capture.get("total_ms")):
            row["snapshot_capture_ms"] = capture["total_ms"]
            row["after_capture_to_live_ms"] = (end - captured) // ms

    phases = instance.get("phases")
    # JSON has a comparable clock. Only the host's timezone-less text
    # records must rely on the matching instance and init key alone.
    if phases:
        phase_time = timestamp(phases)
        if "time" not in phases or (phase_time and lower <= phase_time <= (captured or end)):
            row.update(capture_phases(phases, deployment_id))
    return row


def percentiles(rows, suffixes):
    result = {}
    for key in sorted({k for row in rows for k in row if k.endswith(suffixes)}):
        samples = sorted(row[key] for row in rows if key in row)
        result[key] = {"n": len(samples), "p50": statistics.median(samples),
                       "p95": samples[math.ceil(0.95 * len(samples)) - 1]}
    return result


def report(events):
    deployments = collect(events)
    rows = [row for key, group in deployments.items() if (row := measurements(key, group))]
    result = {"complete": len(rows), "excluded": len(deployments) - len(rows),
              "intervals_ms": percentiles(rows, "_ms")}
    # Older captures have no mode. Never count an unknown or a Full retry
    # as a successful sparse capture or an untracked control.
    by_mode = defaultdict(list)
    by_base = defaultdict(list)
    for row in rows:
        if "create_mode" in row:
            by_mode[row["create_mode"]].append(row)
        if "base_preparation" in row:
            by_base[row["base_preparation"]].append(row)
    if by_mode:
        result["by_create_mode"] = {mode: percentiles(group, ("_ms", "_bytes"))
                                    for mode, group in sorted(by_mode.items())}
    if by_base:
        result["by_base_preparation"] = {mode: percentiles(group, "_ms")
                                         for mode, group in sorted(by_base.items())}
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("paths", nargs="+", help="native qualification logs or daemon JSON lines")
    args = parser.parse_args()
    try:
        summary = report(records(args.paths))
    except OSError:
        parser.error("cannot read input logs")
    if not summary["complete"]:
        parser.error("no complete image deployment traces")
    print(json.dumps(summary, indent=2))


if __name__ == "__main__":
    main()
