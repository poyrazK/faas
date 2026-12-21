#!/usr/bin/env python3
"""Trusted runner for the account-gated AI development pilot. Python 3.10+."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.request import HTTPRedirectHandler, Request, build_opener
from uuid import UUID


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def required(name):
    if not os.environ.get(name):
        raise ValueError(f"Set {name} in the trusted runner environment")
    return os.environ[name]


def request(url, method, token, body=None, environment=None):
    headers = {"Authorization": "Bearer " + token, "Content-Type": "application/json"}
    if environment:
        headers["X-Gregale-AI-Environment"] = environment
    data = None if body is None else json.dumps(body, allow_nan=False).encode()
    try:
        with build_opener(NoRedirect).open(Request(url, data, headers, method=method), timeout=60) as response:
            raw = response.read(1_048_577)
            if len(raw) > 1_048_576:
                raise ValueError("Response too large")
            return (json.loads(raw) if raw else {}), response.headers.get("X-Gregale-AI-Call")
    except HTTPError as exc:
        # Never copy response bodies, prompts or headers into CI logs.
        raise ValueError(f"Gateway returned HTTP {exc.code}") from None
    except (URLError, TimeoutError) as exc:
        raise ValueError("Gateway unavailable") from exc


def endpoint(app, suffix="", method="GET", body=None):
    if not re.fullmatch("[a-z0-9][a-z0-9-]{0,62}", app):
        raise ValueError("Invalid app slug")
    url = f"https://api.gregale.dev/v1/apps/{app}/ai-development{suffix}"
    return request(url, method, required("FAAS_TOKEN"), body)[0]


def read_file(path):
    with Path(path).open("rb") as f:
        raw = f.read(65537)
    if len(raw) > 65536:
        raise ValueError("Fixture files are limited to 64 KiB")
    return raw


def integer(value, minimum=0, maximum=1_000_000):
    if type(value) is not int or not minimum <= value <= maximum:
        raise ValueError("Number out of range")
    return value


def text(value):
    if not isinstance(value, str) or not value.strip() or len(value.encode()) > 8192:
        raise ValueError("Expected nonempty text of at most 8192 bytes")
    return value


def exact_keys(obj, required_keys, optional=()):
    if not isinstance(obj, dict) or not set(required_keys) <= obj.keys() <= set(required_keys) | set(optional):
        raise ValueError("Unexpected or missing fixture fields")


def matches(answer, case):
    if "expected_text" in case:
        return answer == case["expected_text"]
    try:
        actual = json.loads(answer)
    except ValueError:
        return False
    return isinstance(actual, dict) and all(
        key in actual and json.dumps(actual[key], sort_keys=True) == json.dumps(value, sort_keys=True)
        for key, value in case["expected_fields"].items()
    )


def load_suite(path):
    raw = read_file(path)
    suite = json.loads(raw)
    exact_keys(suite, ("name", "version", "source", "cases"))
    if suite["source"] != "synthetic" or not re.fullmatch("[a-z0-9][a-z0-9-]{0,62}", suite["name"]):
        raise ValueError("Only named, synthetic suites can be approved")
    if not isinstance(suite["cases"], list) or not 1 <= len(suite["cases"]) <= 10:
        raise ValueError("Supply one to ten cases")
    ids = set()
    for case in suite["cases"]:
        exact_keys(case, ("id", "input", "baseline", "cost_millicents"),
                   ("recorded_result", "expected_text", "expected_fields"))
        key = text(case["id"])
        if key in ids or not re.fullmatch("[a-z0-9-]{1,64}", key):
            raise ValueError("Case IDs must be distinct labels")
        ids.add(key)
        text(case["input"])
        text(case["baseline"])
        if "recorded_result" in case:
            text(case["recorded_result"])
        integer(case["cost_millicents"])
        if ("expected_text" in case) == ("expected_fields" in case):
            raise ValueError("Choose exactly one assertion per case")
        if "expected_text" in case:
            text(case["expected_text"])
        elif not isinstance(case["expected_fields"], dict) or not case["expected_fields"]:
            raise ValueError("Supply required JSON fields")
    manifest = {"name": suite["name"], "version": integer(suite["version"], 1),
                "digest": hashlib.sha256(raw).hexdigest()}
    return manifest, suite["cases"]


def live_case(app, case, model, prompt):
    # The trusted job provides the destination and credential, never a PR file.
    integration = UUID(required("GREGALE_AI_INTEGRATION"))
    environment = required("GREGALE_AI_ENVIRONMENT")
    if environment not in ("preview", "development"):
        raise ValueError("CI accepts only preview and development credentials")
    messages = []
    if prompt:
        messages.append({"role": "system", "content": prompt})
    content = case["input"]
    if "recorded_result" in case:
        content += "\nRecorded tool result\n" + case["recorded_result"]
    messages.append({"role": "user", "content": content})
    payload = {"model": model, "messages": messages, "max_tokens": 256}
    result, call_id = request(f"https://ai.gregale.dev/i/{integration}/v1/chat/completions",
                              "POST", required("GREGALE_AI_TOKEN"), payload, environment)
    answer = text(result["choices"][0]["message"]["content"])
    # The provider response can arrive before the gateway commits settlement.
    for delay in (0, .25, .5, 1, 2):
        time.sleep(delay)
        for call in endpoint(app)["calls"]:
            if call_id and call["id"] == call_id and call["environment"] == environment and call["status"] is not None:
                if not 200 <= call["status"] < 300:
                    raise ValueError("Provider call failed")
                return answer, integer(call["cost_millicents"], maximum=10**12)
    raise ValueError("Missing settled cost. The comparison is inconclusive")


def check(app, manifest, cases, candidate_path, paid):
    # A missing flag or unapproved revision fails closed before any generation.
    if endpoint(app, "/checks", "POST", manifest) != manifest:
        raise ValueError("Approval mismatch")
    candidate = json.loads(read_file(candidate_path))
    if paid:
        exact_keys(candidate, ("change", "model"), ("prompt",))
        text(candidate["model"])
        if "prompt" in candidate:
            text(candidate["prompt"])
    else:
        exact_keys(candidate, ("change", "answers"))
        answers = candidate["answers"]
        exact_keys(answers, [case["id"] for case in cases])
        for response in answers.values():
            exact_keys(response, ("text", "cost_millicents"))
            text(response["text"])
            integer(response["cost_millicents"])
    change = candidate["change"]
    if change not in ("model", "prompt", "tool"):
        raise ValueError("Unknown change type")
    base = cost = passed = baseline_passed = 0
    for case in cases:
        if paid:
            answer, amount = live_case(app, case, candidate["model"], candidate.get("prompt"))
        else:
            answer = answers[case["id"]]["text"]
            amount = answers[case["id"]]["cost_millicents"]
        cost += amount
        base += case["cost_millicents"]
        passed += matches(answer, case)
        baseline_passed += matches(case["baseline"], case)
    mode = "Live candidate" if paid else "Fixture estimates"
    verdict = "Pass" if passed == len(cases) else "Fail"
    summary = (
        f"### AI gateway · {verdict}\n\n"
        f"{manifest['name']} v{manifest['version']} · {manifest['digest'][:12]} · {change} · {mode}\n\n"
        "| Metric | Recorded baseline | Candidate |\n| --- | ---: | ---: |\n"
        f"| Passing assertions | {baseline_passed}/{len(cases)} | {passed}/{len(cases)} |\n"
        f"| AI cost (USD) | {base/100000:.5f} | {cost/100000:.5f} |\n\n"
        f"Cost change (USD) {(cost-base)/100000:+.5f}\n"
    )
    return summary, passed == len(cases)


def publish(summary, pr):
    print(summary)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as out:
            out.write(summary + "\n")
    if pr is not None:
        repo = required("GITHUB_REPOSITORY")
        if not re.fullmatch(r"[\w.-]+/[\w.-]+", repo) or pr < 1:
            raise ValueError("Invalid PR destination")
        request(f"https://api.github.com/repos/{repo}/issues/{pr}/comments",
                "POST", required("GH_TOKEN"), {"body": summary})


def issue(args):
    data = {"name": args.name, "models": args.model, "environment": args.environment,
            "budget_millicents": args.budget, "expires_in_hours": args.hours,
            "approve_preview": args.approve_preview}
    if args.byok:
        data["authorization"] = "Bearer " + required("OPENAI_API_KEY")
    else:
        data["integration_id"] = str(UUID(args.integration))
    # Reserve the output path first. Never print the bearer to stdout.
    with open(args.token_out, "x", opener=lambda path, flags: os.open(path, flags, 0o600)) as f:
        try:
            result = endpoint(args.app, "/tokens", "POST", data)
            f.write(result["token"] + "\n")
        except Exception:
            Path(args.token_out).unlink(missing_ok=True)
            raise
    print(json.dumps(result["access_token"], indent=2))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", required=True)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("status")
    commands.add_parser("revoke").add_argument("id")
    create = commands.add_parser("issue")
    create.add_argument("--name", required=True)
    create.add_argument("--environment", choices=["production", "preview", "development"], required=True)
    create.add_argument("--approve-preview", action="store_true")
    binding = create.add_mutually_exclusive_group(required=True)
    binding.add_argument("--byok", action="store_true")
    binding.add_argument("--integration")
    create.add_argument("--model", action="append", required=True)
    create.add_argument("--token-out", required=True)
    create.add_argument("--hours", type=int, default=1)
    create.add_argument("--budget", type=int, required=True, help="Millicents")
    commands.add_parser("approve").add_argument("suite")
    run = commands.add_parser("check")
    run.add_argument("suite")
    run.add_argument("candidate")
    run.add_argument("--paid", action="store_true")
    run.add_argument("--post-pr", type=int)
    args = parser.parse_args()
    if args.command == "issue":
        issue(args)
    elif args.command == "revoke":
        endpoint(args.app, f"/tokens/{UUID(args.id)}", "DELETE")
    elif args.command == "status":
        print(json.dumps(endpoint(args.app), indent=2))
    else:
        manifest, cases = load_suite(args.suite)
        if args.command == "approve":
            print(json.dumps(endpoint(args.app, "/suites", "PUT", manifest)))
        else:
            summary, passed = check(args.app, manifest, cases, args.candidate, args.paid)
            publish(summary, args.post_pr)
            return 0 if passed else 1
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (ValueError, KeyError, IndexError, TypeError, OSError, RecursionError):
        # Invalid files and unavailable services must never turn into a passing check.
        print("AI gateway operation failed. Check account access, fixture approval and limits.", file=sys.stderr)
        sys.exit(2)
