"""Wait for a fixed review window, then save it and report the CLI's gate."""

import html
import json
import os
import re
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import quote, urlsplit
from uuid import UUID


# Allow the public request envelope and telemetry delivery to settle, plus
# five minutes for polling and saving. See api.RouteReleaseEvidenceSettleLag.
SETTLEMENT_TIMEOUT = 33 * 60
DEFAULT_ROLLOUT_TIMEOUT = 20 * 60
POLL_INTERVAL = 10
CLI_TIMEOUT = 40
RETRYABLE_STATUSES = (408, 429, 500, 502, 503, 504, 520, 521, 522, 523, 524)
DIGEST = re.compile(r"[0-9a-f]{64}")
SLUG = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?")
TIMESTAMP = re.compile(
    r"(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})"
)
VERDICT_LABELS = {
    "regressed": "Regressed",
    "within_policy": "Within policy",
    "unknown": "Unknown",
}
GATE_FLAGS = {
    "report-only": (),
    "regression-only": ("--require-current", "--fail-on-regression"),
    "strict": ("--require-current", "--fail-on-regression", "--fail-on-incomplete"),
}


class ReviewError(Exception):
    pass


class StaleReview(ReviewError):
    pass


def timestamp(value):
    match = TIMESTAMP.fullmatch(value) if isinstance(value, str) else None
    if not match:
        raise ReviewError("The review needs exact RFC3339 start and end timestamps.")
    seconds, fraction, zone = match.groups()
    try:
        instant = datetime.fromisoformat(
            seconds + zone.replace("Z", "+00:00")
        ).astimezone(timezone.utc)
    except (ValueError, OverflowError):
        raise ReviewError("The requested review timestamp is invalid.") from None
    return instant, int((fraction or "").ljust(9, "0"))


def whole_minute(value):
    instant, fraction = value
    return instant.second == 0 and fraction == 0


def validate_id(value):
    try:
        parsed = UUID(value)
    except ValueError:
        return False
    return parsed.int != 0 and str(parsed) == value


def valid_digest(value):
    return isinstance(value, str) and DIGEST.fullmatch(value) is not None


def required(name):
    value = os.environ.get(name, "")
    if not value.strip():
        raise ReviewError(f"Missing {name} for the route release review.")
    return value


def write_outputs(**values):
    if output := os.environ.get("GITHUB_OUTPUT"):
        with open(output, "a", encoding="utf-8") as handle:
            for name, value in values.items():
                handle.write(f"{name.replace('_', '-')}={value}\n")


def write_summary(text):
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(summary, "a", encoding="utf-8") as handle:
            handle.write(text + "\n")
    else:
        print(text)


def cli_json(
    command, deadline, operation, token, allow_gate_failure=False, retry_stale_review=False
):
    statuses = (0, 1) if allow_gate_failure else (0,)
    token_bytes = token.encode()
    while (remaining := deadline - time.monotonic()) > 0:
        pause = POLL_INTERVAL
        try:
            result = subprocess.run(
                command,
                stdin=subprocess.DEVNULL,
                capture_output=True,
                timeout=min(CLI_TIMEOUT, remaining),
                check=False,
            )
        except subprocess.TimeoutExpired:
            pass
        except OSError:
            raise ReviewError("Could not start the configured Gregale CLI.") from None
        else:
            if token_bytes in result.stdout:
                raise ReviewError(f"Gregale CLI returned unexpected output while trying to {operation}.")
            if result.returncode in statuses:
                break
            problem = cli_problem(result.stderr)
            if retry_stale_review and result.returncode == 5 and stale_review_problem(problem):
                raise StaleReview("Route review evidence changed while saving.")
            if result.returncode != 3 or problem.get("status") not in RETRYABLE_STATUSES:
                raise ReviewError(
                    f"Gregale CLI could not {operation}. Check the release pair and credential."
                )
            retry_after = problem.get("retry_after_seconds")
            if type(retry_after) is int:
                pause = max(pause, retry_after)
        time.sleep(max(0, min(pause, deadline - time.monotonic())))
    else:
        raise ReviewError(
            f"Gregale CLI could not {operation} before the polling deadline."
        )
    try:
        data = json.loads(result.stdout)
    except ValueError:
        raise ReviewError(
            f"Gregale CLI did not return JSON when trying to {operation}."
        ) from None
    if not isinstance(data, dict):
        raise ReviewError(
            f"Gregale CLI did not return a review when trying to {operation}."
        )
    return data, result.returncode


def cli_problem(stderr):
    try:
        problem = json.loads(stderr)
    except ValueError:
        return {}
    return problem if isinstance(problem, dict) else {}


def stale_review_problem(problem):
    return (
        problem.get("status") == 409
        and problem.get("code") == "conflict"
        and problem.get("title") == "Route review evidence changed"
    )


def validate_selection(report, environment, baseline, candidate, start, end):
    if (
        report.get("scope") != environment
        or report.get("baseline_deployment_id") != baseline
        or report.get("candidate_deployment_id") != candidate
        or not report.get("app_id")
        or bool(report.get("environment_id")) != (environment != "default")
        or timestamp(report.get("from")) != start
    ):
        raise ReviewError(
            "The API returned a different release pair, environment, or window start."
        )
    observed_end = timestamp(report.get("until"))
    if not start < observed_end <= end:
        raise ReviewError(
            "The API returned time bounds outside the requested canary window."
        )
    return observed_end


def table_cell(value):
    # Route labels and telemetry diagnostics come from the report. Keep them
    # as table text, including labels containing Markdown or HTML.
    escaped = html.escape(" ".join(str(value).split()))
    return re.sub(r"[|\[\]`*_!~]", lambda match: f"&#{ord(match[0])};", escaped)


def summarize(snapshot, release_url, mode, blocked):
    evidence = snapshot["evidence"]
    status = "Blocked" if blocked else "Passed"
    if mode == "report-only":
        status = "Reported"
    lines = [
        "## Routes release review",
        "",
        f"**{status}** · [Candidate release]({release_url})",
        f"Mode `{mode}`",
    ]
    if environment_id := evidence.get("environment_id"):
        lines.append(f"Environment ID `{table_cell(environment_id)}`")
    lines.extend([
        "",
        f"Baseline `{evidence['baseline_deployment_id']}` · Evidence `{snapshot['evidence_sha256']}`",
        f"Window `{evidence['from']}` to `{evidence['until']}`",
        "",
        "| Route | Verdict | Evidence |",
        "| --- | --- | --- |",
    ])
    for row in evidence["routes"]:
        verdict = row["verdict"]
        details = []
        if verdict.get("reason"):
            details.append(verdict["reason"].replace("_", " "))
        for signal in verdict.get("signals") or []:
            if signal.get("status") == "unknown" and signal.get("reason"):
                details.append(
                    f"{signal['metric'].replace('_', ' ')} ({signal['reason'].replace('_', ' ')})"
                )
        details.extend(
            gap.replace("_", " ") for gap in verdict.get("telemetry_gaps") or []
        )
        route = table_cell(f"{row['method']} {row['path']}")
        verdict_label = VERDICT_LABELS.get(verdict["status"], "Unknown")
        lines.append(
            f"| {route} | {verdict_label} | {table_cell(' · '.join(details)) or '—'} |"
        )
    return "\n".join(lines)


def review_target():
    app, environment = required("REVIEW_APP"), required("REVIEW_ENVIRONMENT")
    if not SLUG.fullmatch(app) or not SLUG.fullmatch(environment):
        raise ReviewError("Select an app slug and environment slug.")
    token = required("GREGALE_TOKEN")
    try:
        api = urlsplit(required("GREGALE_API_URL"))
        if (
            not api.hostname
            or api.username is not None
            or api.path not in ("", "/")
            or api.query
            or api.fragment
        ):
            raise ReviewError("Select a trusted Gregale HTTPS API origin.")
        local = api.scheme == "http" and api.hostname in (
            "127.0.0.1",
            "::1",
            "localhost",
        )
        if api.scheme != "https" and not local:
            raise ReviewError("Select a trusted Gregale HTTPS API origin.")
    except ValueError:
        raise ReviewError("Select a trusted Gregale HTTPS API origin.") from None

    selector = (
        ["--scope", "default"]
        if environment == "default"
        else ["--environment", environment]
    )
    return app, environment, token, selector, api


def prepare():
    app, environment, token, selector, _ = review_target()
    supplied = required("REVIEW_CANDIDATE")
    try:
        parsed = UUID(supplied)
    except ValueError:
        raise ReviewError("Select a candidate deployment UUID.") from None
    candidate = str(parsed)
    if not parsed.int or supplied.lower() not in (candidate, parsed.hex):
        raise ReviewError("Select a candidate deployment UUID.")
    command = [
        required("REVIEW_CLI"),
        "api",
        "route",
        "reviews",
        "prepare",
        app,
        "--candidate",
        candidate,
        *selector,
        "--json",
    ]
    try:
        rollout_timeout = int(
            os.environ.get("REVIEW_ROLLOUT_TIMEOUT_SECONDS", str(DEFAULT_ROLLOUT_TIMEOUT))
        )
        timeout = rollout_timeout + SETTLEMENT_TIMEOUT
        deadline = time.monotonic() + timeout
    except (ValueError, OverflowError):
        raise ReviewError("The rollout timeout must be a nonnegative number of seconds.") from None
    if rollout_timeout < 0:
        raise ReviewError("The rollout timeout must be a nonnegative number of seconds.")
    report = None
    while time.monotonic() < deadline:
        report, _ = cli_json(command, deadline, "find the canary window", token)
        if (
            not report.get("app_id")
            or report.get("scope") != environment
            or report.get("candidate_deployment_id") != candidate
            or bool(report.get("environment_id")) != (environment != "default")
        ):
            raise ReviewError("The API returned a different candidate or environment.")
        if report.get("status") != "open_window":
            break
        time.sleep(max(0, min(POLL_INTERVAL, deadline - time.monotonic())))
    else:
        write_outputs(status="open_window")
        write_summary(
            f"The rollout window is still open or settling after {timeout} seconds."
        )
        return 1

    status = report.get("status")
    reasons = {
        "budgets_unconfigured": "The selected environment has no enabled route budgets.",
        "window_unavailable": "The candidate needs a closed rollout window with whole minutes and complete retained telemetry.",
        "missing_baseline": "Retained telemetry could not establish a baseline that served alongside the candidate.",
        "ambiguous_baseline": "Multiple releases served alongside the candidate. Supply an explicit baseline and window.",
        "insufficient_shared_minutes": "The candidate and baseline shared too few whole minutes to prepare a review.",
    }
    if isinstance(status, str) and status in reasons:
        write_outputs(status=status)
        write_summary(reasons[status])
        return 1
    if status != "ready":
        raise ReviewError("Gregale returned an unrecognized canary window status.")

    baseline = report.get("baseline_deployment_id")
    start_raw, end_raw = report.get("from"), report.get("until")
    start, end = timestamp(start_raw), timestamp(end_raw)
    now = datetime.now(timezone.utc)
    if (
        not isinstance(baseline, str)
        or not validate_id(baseline)
        or baseline == candidate
        or not whole_minute(start)
        or not whole_minute(end)
        or not start < end <= (now.replace(microsecond=0), now.microsecond * 1000)
    ):
        raise ReviewError("Gregale returned an invalid baseline or closed window.")
    write_outputs(
        status="ready",
        baseline=baseline,
        candidate=candidate,
        **{"from": start_raw, "until": end_raw},
    )
    return 0


def ingestion_pending(review):
    return any(
        "telemetry_ingestion_pending" in (verdict.get("telemetry_gaps") or [])
        for row in (review.get("routes") or [])
        if isinstance(row, dict) and isinstance(verdict := row.get("verdict"), dict)
    )


def run():
    mode = os.environ.get("REVIEW_MODE", "strict")
    if mode not in GATE_FLAGS:
        raise ReviewError("Select report-only, regression-only, or strict mode.")
    gate_flags = GATE_FLAGS[mode]
    app, environment, token, selector, api = review_target()
    baseline, candidate = required("REVIEW_BASELINE"), required("REVIEW_CANDIDATE")
    if not validate_id(baseline) or not validate_id(candidate) or baseline == candidate:
        raise ReviewError("Select two different canonical deployment UUIDs.")
    start_raw, end_raw = required("REVIEW_FROM"), required("REVIEW_UNTIL")
    start, end = timestamp(start_raw), timestamp(end_raw)
    if not whole_minute(start) or not whole_minute(end):
        raise ReviewError("The review window must start and end on whole UTC minutes.")
    now = datetime.now(timezone.utc)
    if not start < end <= (now.replace(microsecond=0), now.microsecond * 1000):
        raise ReviewError("Select a closed window with a start earlier than its end.")
    console_origin = f"{api.scheme}://{api.netloc}"
    if console_origin.lower() in ("https://api.gregale.dev", "https://api.gregale.dev:443"):
        console_origin = "https://gregale.dev"
    release_url = quote(f"{console_origin}/dashboard/releases/{candidate}", safe=":/[]%")
    write_outputs(release_url=release_url)
    command = [
        required("REVIEW_CLI"),
        "api",
        "route",
        "compare",
        app,
        "--budgeted",
        "--baseline",
        baseline,
        "--candidate",
        candidate,
        *selector,
        "--since",
        start_raw,
        "--until",
        end_raw,
        "--json",
    ]
    deadline = time.monotonic() + SETTLEMENT_TIMEOUT
    while time.monotonic() < deadline:
        report, _ = cli_json(command, deadline, "read the review", token)
        observed_end = validate_selection(
            report, environment, baseline, candidate, start, end
        )
        if report.get("reason") == "budgets_unconfigured":
            raise ReviewError("The selected environment has no enabled route budgets.")
        if (
            observed_end == end
            and valid_digest(report.get("evidence_sha256"))
            and not ingestion_pending(report)
            and time.monotonic() < deadline
        ):
            try:
                snapshot, exit_code = cli_json(
                    [
                        *command,
                        "--save-review",
                        "--evidence-sha256", report["evidence_sha256"],
                        *gate_flags,
                    ],
                    deadline,
                    "save the review",
                    token,
                    allow_gate_failure=bool(gate_flags),
                    retry_stale_review=True,
                )
            except StaleReview:
                pass
            else:
                evidence = snapshot.get("evidence")
                if not isinstance(evidence, dict) or not ingestion_pending(evidence):
                    break
        time.sleep(max(0, min(POLL_INTERVAL, deadline - time.monotonic())))
    else:
        raise ReviewError(
            "The requested review window did not settle within 33 minutes."
        )

    digest = snapshot.get("evidence_sha256")
    if (
        digest != report["evidence_sha256"]
        or not isinstance(evidence, dict)
        or evidence.get("version") != 1
        or evidence.get("app_id") != report["app_id"]
        or evidence.get("environment_id") != report.get("environment_id")
        or validate_selection(evidence, environment, baseline, candidate, start, end)
        != end
        or not isinstance(evidence.get("routes"), list)
        or not evidence.get("routes")
    ):
        raise ReviewError(
            "Gregale did not confirm a saved review for the exact canary window."
        )
    timestamp(snapshot.get("saved_at"))
    try:
        summary = summarize(snapshot, release_url, mode, blocked=exit_code != 0)
    except (AttributeError, KeyError, TypeError):
        raise ReviewError(
            "The saved review did not contain valid route verdicts."
        ) from None
    artifact_prefix = "gregale-route-review-"
    directory = Path(
        tempfile.mkdtemp(
            prefix=artifact_prefix, dir=os.environ.get("RUNNER_TEMP")
        )
    )
    path = directory / "route-review.json"
    path.write_text(json.dumps(snapshot, indent=2) + "\n", encoding="utf-8")
    artifact_suffix = directory.name[len(artifact_prefix):]
    write_outputs(
        status="blocked" if exit_code else "passed",
        evidence_sha256=digest,
        evidence_path=path,
        artifact_name=f"route-review-{candidate}-{baseline}-{digest}-{artifact_suffix}",
    )
    write_summary(summary)
    return exit_code


def main(operation=run):
    try:
        return operation()
    except ReviewError as err:
        write_outputs(status="failed")
        write_summary(f"## Routes release review\n\n**Failed** · {err}")
        return 1


if __name__ == "__main__":
    raise SystemExit(main(prepare if sys.argv[1:] == ["--prepare"] else run))
