#!/usr/bin/env bash
set -euo pipefail

report=$(mktemp)
trap 'rm -f "$report"' EXIT
args=(--json)
if [[ -n "${GREG_ORGANIZATION:-}" ]]; then
	args+=(--org "$GREG_ORGANIZATION")
fi
args+=(postgres promotion-capture verify --project "$GREG_PROJECT" --scope "$GREG_ENVIRONMENT"
	--wait --timeout "$GREG_TIMEOUT" --min-slowdown-percent "$GREG_MIN_SLOWDOWN_PERCENT"
	--min-added-ms-per-minute "$GREG_MIN_ADDED_MS_PER_MINUTE")
if [[ "${GREG_EXPLAIN:-false}" == "true" ]]; then
	args+=(--explain)
fi
args+=(-- "$GREG_PROMOTION_ID")
cli_status=0
gregale "${args[@]}" > "$report" || cli_status=$?

python3 - "$report" "$cli_status" <<'PY'
import json
import os
import re
import shlex
import subprocess
import sys
import uuid


def parse_uuid(value):
    try:
        return uuid.UUID(value)
    except (AttributeError, TypeError, ValueError):
        return None


def write_result(status, code, promotion=None, release=None, explanation=None):
    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        out.write(f"status={status}\ncode={code}\n")
    with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
        summary.write(f"### Gregale PostgreSQL promotion verification\n\n**{status}** (`{code}`)\n")
        if promotion:
            summary.write(f"\nPromotion `{promotion}`\n")
        if release:
            summary.write(f"\nTarget release `{release}`\n")
        if status == "regressed" and isinstance(explanation, dict) and explanation.get("scope") == "database_wide":
            count = explanation.get("matching_query_count")
            added = explanation.get("largest_added_execution_ms_per_minute")
            if type(count) is int and count > 0 and type(added) in (int, float) and 0 < added <= sys.float_info.max:
                subject = "query" if count == 1 else "queries"
                summary.write(f"\n{count} database-wide {subject} exceeded budget. The largest added {added:,.1f} ms/min.\n")


def summary_timestamp(value):
    if isinstance(value, str) and re.fullmatch(
        r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?(?:Z|[+-][0-9]{2}:[0-9]{2})",
        value,
    ):
        return value
    return None


def read_timeline(command, promotion, release, project, environment):
    try:
        result = subprocess.run(
            ["gregale", "--json", "--http-retries=0", *command],
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            check=True,
            timeout=15,
        )
        timeline = json.loads(result.stdout)
    except (OSError, subprocess.SubprocessError, ValueError):
        return "unavailable", None, None

    if (
        not isinstance(timeline, dict)
        or parse_uuid(timeline.get("promotion_id")) != promotion
        or parse_uuid(timeline.get("target_release_id")) != release
        or timeline.get("project") != project
        or timeline.get("environment") != environment
    ):
        return "unavailable", None, None

    snapshot = timeline.get("snapshot")
    if not isinstance(snapshot, dict):
        return "unavailable", None, None
    status = snapshot.get("status")
    saved_at = summary_timestamp(snapshot.get("saved_at"))
    expires_at = summary_timestamp(snapshot.get("expires_at"))
    if status not in ("saved", "pending", "not_recorded", "expired", "unavailable"):
        return "unavailable", None, None
    if status == "saved" and (not saved_at or not expires_at):
        return "unavailable", None, None
    return status, saved_at, expires_at


def write_timeline(report, promotion, release):
    project = report["project"]
    environment = report["environment"]
    organization = os.environ.get("GREG_ORGANIZATION", "").strip()
    selectors = []
    if organization:
        selectors.extend(["--org", organization])
    selectors.extend([
        "postgres", "promotion-capture", "timeline", str(promotion),
        "--project", project, "--scope", environment, "--saved",
    ])
    status, saved_at, expires_at = "unavailable", None, None
    # Only render commands built from slugs and exact IDs in validated reports.
    if release and release.int and all(
        re.fullmatch(r"[a-z0-9][a-z0-9-]*", slug) for slug in filter(None, (project, environment, organization))
    ):
        status, saved_at, expires_at = read_timeline(selectors, promotion, release, project, environment)

    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        out.write(f"timeline-status={status}\n")
        if status == "saved":
            follow_up = {
                "tool": "gregale_get_postgres_promotion_timeline",
                "arguments": {
                    "project": project,
                    "environment": environment,
                    "promotion_id": str(promotion),
                    "saved": True,
                    "by_binding": True,
                },
            }
            out.write(f"timeline-follow-up={json.dumps(follow_up, separators=(',', ':'))}\n")
    with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as summary:
        summary.write(f"\n#### Saved PostgreSQL promotion timeline\n\nSnapshot `{status}`\n")
        if status == "saved":
            summary.write(f"\nSaved at `{saved_at}`\n")
        if expires_at:
            summary.write(f"\nExpires at `{expires_at}`\n")
        if status == "pending":
            retry_at = summary_timestamp(report.get("retry_at"))
            if retry_at:
                summary.write(f"\nCheck again after `{retry_at}`\n")
        if status == "saved":
            command = " ".join(shlex.quote(arg) for arg in ["gregale", *selectors, "--by-binding"])
            summary.write(f"\n```sh\n{command}\n```\n")


try:
    with open(sys.argv[1]) as source:
        report = json.load(source)
except (OSError, ValueError):
    report = None
if not isinstance(report, dict) or "status" not in report:
    write_result("error", "verification_report_unavailable")
    sys.exit(1)

promotion = parse_uuid(report.get("promotion_id"))
release = parse_uuid(report.get("target_release_id"))
expected_release = parse_uuid(os.environ["GREG_TARGET_RELEASE_ID"])
status, code = report["status"], report.get("code")
if (not promotion or promotion != parse_uuid(os.environ["GREG_PROMOTION_ID"])
        or not expected_release or (report.get("target_release_id") and release != expected_release)
        or (status in ("passed", "regressed") and not release)
        or report.get("project") != os.environ["GREG_PROJECT"]
        or report.get("environment") != os.environ["GREG_ENVIRONMENT"]):
    write_result("error", "verification_release_mismatch")
    sys.exit(1)
if (status not in ("passed", "regressed", "pending", "inconclusive", "timed_out")
        or not isinstance(code, str) or not re.fullmatch(r"[a-z0-9_]+", code)
        or (status == "passed") != (int(sys.argv[2]) == 0)):
    write_result("error", "verification_report_invalid", promotion, release)
    sys.exit(1)
explanation = report.get("explanation") if os.environ.get("GREG_EXPLAIN") == "true" else None
write_result(status, code, promotion, release, explanation)
if os.environ.get("GREG_INCLUDE_TIMELINE") == "true":
    write_timeline(report, promotion, release)
sys.exit(0 if status == "passed" else 1)
PY
