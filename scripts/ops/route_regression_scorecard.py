#!/usr/bin/env python3
"""Summarize route regression shadow logs and optional incident reviews."""

import argparse
from collections import Counter, defaultdict
import csv
from datetime import datetime
import json
import shlex
from statistics import median
import sys

EVALUATION = "route regression shadow evaluation"
TRANSITION = "route regression shadow transition"
MESSAGES = (EVALUATION, TRANSITION)


def read_event(line):
    try:
        record = json.loads(line)
    except json.JSONDecodeError:
        record = line
    if isinstance(record, dict) and "MESSAGE" in record:
        return read_event(record["MESSAGE"])
    if isinstance(record, dict):
        return record if record.get("msg") in MESSAGES else None
    if not isinstance(record, str):
        return None

    for message in MESSAGES:
        prefix, found, suffix = record.partition(message)
        if found and (prefix.endswith("INFO ") or prefix.endswith('msg="')):
            attributes = dict(
                field.split("=", 1)
                for field in shlex.split(suffix.removeprefix('"'))
                if "=" in field
            )
            return {"msg": message, **attributes}
    return None


def scope(event):
    return event["app_id"], event["deployment_id"], str(event["revision"]), event["window_until"]


def load_reviews(path):
    if path is None:
        return {}
    with open(path, newline="", encoding="utf-8") as source:
        reviews = {}
        for row in csv.DictReader(source):
            incident = row.get("incident_id")
            outcome = row.get("outcome")
            if not incident or outcome not in ("confirmed", "false_positive") or incident in reviews:
                raise ValueError("reviews need unique incident_id values and a confirmed or false_positive outcome")
            reviews[incident] = outcome
        return reviews


def summarize(lines, reviews):
    evaluated = set()
    windows = Counter()
    route_windows = Counter()
    openings = {}
    recoveries = set()
    opening_groups = defaultdict(set)
    for line in lines:
        event = read_event(line)
        if event is None:
            continue
        if event["msg"] == EVALUATION:
            key = scope(event)
            if key in evaluated:
                continue
            evaluated.add(key)
            status = event["status"]
            windows[status] += 1
            total, scored = int(event["configured_routes"]), int(event["scored_routes"])
            route_windows["scored"] += scored
            reason = "insufficient_samples_or_baseline" if status == "available" else status
            route_windows[reason] += total - scored
        elif "window_until" in event:
            incident = event["incident_id"]
            if event["status"] == "open":
                opening_groups[(*scope(event), str(event["route_index"]))].add(incident)
                opened = datetime.fromisoformat(event["checked_at"].replace("Z", "+00:00"))
                until = datetime.fromisoformat(event["window_until"].replace("Z", "+00:00"))
                openings[incident] = (opened - until).total_seconds()
            elif event["status"] == "recovered":
                recoveries.add(incident)
    outcomes = Counter(reviews.get(incident, "unreviewed") for incident in openings)
    return {
        "windows": dict(windows),
        "route_windows": dict(route_windows),
        "incidents": {
            "opened": len(openings),
            "recovered": len(recoveries),
            "duplicate_openings": sum(len(ids) - 1 for ids in opening_groups.values()),
        },
        "median_seconds_from_window_end_to_detection": median(openings.values()) if openings else None,
        "reviews": dict(outcomes),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--reviews", help="CSV with incident_id and outcome columns")
    args = parser.parse_args()
    try:
        result = summarize(sys.stdin, load_reviews(args.reviews))
    except (KeyError, TypeError, ValueError) as exc:
        parser.error(f"invalid regression log or review row: {exc}")
    json.dump(result, sys.stdout, indent=2, sort_keys=True)
    print()


if __name__ == "__main__":
    main()
