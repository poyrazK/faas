#!/usr/bin/env python3
"""Run ci-light on main when the day's caches are missing.

Pull requests restore the Go caches ci-light saves on main. Merges to main
run no CI (docs/adr/20261029121500-light-pull-request-ci.md, amendment 2),
so cancel-conflicted-pr-runs.yml, which runs on every merge, calls this. It
dispatches main-caches.yml, which calls ci-light on main only. A
missing cache is a new UTC day, a go.sum change, a failed run or an evicted
entry. One run saves every family.

Nothing is dispatched while a main-caches run is active, or within
COOLDOWN of the last one, so a red main or a full cache budget costs at most
one run per COOLDOWN.

Usage: GH_TOKEN=... scripts/ci/warm_main_caches.py --repo owner/name
"""
from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import json
import os
import pathlib
import re
import sys
import urllib.parse
import urllib.request

LIGHT = "ci-light.yml"         # saves the caches, sets the Go version
WORKFLOW = "main-caches.yml"   # calls it on main
FAMILIES = ("go-lint", "go-light-checks", "go-light-test-1", "go-light-test-2", "go-light-test-3", "go-light-boot")
COOLDOWN = dt.timedelta(hours=3)
MAIN = "refs/heads/main"


class GitHub:
    def __init__(self, repo: str, token: str):
        self.repo, self.token = repo, token

    def _send(self, path: str, body: dict | None = None):
        req = urllib.request.Request(f"https://api.github.com/repos/{self.repo}/{path}",
                                     data=json.dumps(body).encode() if body is not None else None,
                                     headers={"Authorization": f"Bearer {self.token}",
                                              "Accept": "application/vnd.github+json",
                                              "X-GitHub-Api-Version": "2022-11-28"})
        with urllib.request.urlopen(req, timeout=30) as resp:
            raw = resp.read()
        return json.loads(raw) if raw else {}

    def get(self, path: str, params: dict):
        return self._send(f"{path}?{urllib.parse.urlencode(params)}")

    def post(self, path: str, body: dict):
        return self._send(path, body)


def hash_files(content: bytes) -> str:
    """GitHub's hashFiles() of one file: the SHA-256 of its SHA-256."""
    return hashlib.sha256(hashlib.sha256(content).digest()).hexdigest()


def go_version(workflow: str) -> str:
    match = re.search(r'^  GO_VERSION: "([^"]+)"', workflow, re.M)
    if not match:
        raise ValueError(f"{LIGHT} sets no GO_VERSION")
    return match.group(1)


def missing(gh, version: str, sums: str, now: dt.datetime) -> list[str]:
    """The families with no cache on main for today and this go.sum."""
    out = []
    for family in FAMILIES:
        key = f"{family}-Linux-go{version}-{sums}-{now:%Y-%m-%d}"
        found = gh.get("actions/caches", {"key": key, "ref": MAIN}).get("actions_caches", [])
        if not any(c.get("key") == key for c in found):
            out.append(family)
    return out


def recent_run(gh, now: dt.datetime) -> str | None:
    """Why no run may start now: one on main is active or recent."""
    runs = gh.get(f"actions/workflows/{WORKFLOW}/runs",
                  {"branch": "main", "event": "workflow_dispatch", "per_page": 5}).get("workflow_runs", [])
    for run in runs:
        if run["status"] != "completed":
            return f"{run['html_url']} is {run['status']}"
        if now - dt.datetime.fromisoformat(run["created_at"].replace("Z", "+00:00")) < COOLDOWN:
            return f"{run['html_url']} ran within {COOLDOWN}"
    return None


def warm(gh, version: str, sums: str, now: dt.datetime) -> str:
    gone = missing(gh, version, sums, now)
    if not gone:
        return "today's caches exist"
    why = recent_run(gh, now)
    if why:
        return f"missing {', '.join(gone)}; not dispatching: {why}"
    gh.post(f"actions/workflows/{WORKFLOW}/dispatches", {"ref": "main"})
    return f"missing {', '.join(gone)}; dispatched {WORKFLOW} on main"


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--repo", required=True)
    args = ap.parse_args(argv)
    root = pathlib.Path(__file__).resolve().parents[2]
    version = go_version((root / ".github/workflows" / LIGHT).read_text(encoding="utf-8"))
    sums = hash_files((root / "go.sum").read_bytes())
    print(warm(GitHub(args.repo, os.environ["GH_TOKEN"]), version, sums, dt.datetime.now(dt.timezone.utc)))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
