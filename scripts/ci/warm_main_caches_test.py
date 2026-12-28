#!/usr/bin/env python3
"""Unit tests for warm_main_caches.py."""
import datetime as dt
import importlib.util
import pathlib
import re
import unittest

HERE = pathlib.Path(__file__).parent
spec = importlib.util.spec_from_file_location("warm_main_caches", HERE / "warm_main_caches.py")
wm = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wm)

NOW = dt.datetime(2026, 12, 23, 1, 0, tzinfo=dt.timezone.utc)
LIGHT = (HERE.parents[1] / ".github/workflows/ci-light.yml").read_text(encoding="utf-8")


class FakeGitHub:
    def __init__(self, families=wm.FAMILIES, day="2026-12-23", runs=()):
        self.keys = {f"{f}-Linux-go1.2.3-abc-{day}" for f in families}
        self.runs, self.posted = list(runs), []

    def get(self, path, params):
        if path == "actions/caches":
            assert params["ref"] == "refs/heads/main"
            return {"actions_caches": [{"key": k} for k in self.keys if k.startswith(params["key"])]}
        assert path == "actions/workflows/main-caches.yml/runs"
        return {"workflow_runs": self.runs}

    def post(self, path, body):
        self.posted.append((path, body))


def run(status, created):
    return {"status": status, "created_at": created, "html_url": "https://r"}


class WarmTest(unittest.TestCase):
    def warm(self, gh):
        return wm.warm(gh, "1.2.3", "abc", NOW), len(gh.posted)

    def test_present_caches_dispatch_nothing(self):
        self.assertEqual(self.warm(FakeGitHub()), ("today's caches exist", 0))

    def test_a_new_day_or_an_evicted_family_dispatches_one_run(self):
        for gh in (FakeGitHub(day="2026-12-22"), FakeGitHub(families=wm.FAMILIES[1:]),
                   FakeGitHub(families=(), runs=[run("completed", "2026-12-22T21:59:00Z")])):
            self.assertEqual(self.warm(gh)[1], 1)
            self.assertEqual(gh.posted, [("actions/workflows/main-caches.yml/dispatches", {"ref": "main"})])

    def test_an_active_or_recent_run_holds_the_dispatch(self):
        for r in (run("in_progress", "2026-12-22T10:00:00Z"), run("queued", "2026-12-23T00:59:00Z"),
                  run("completed", "2026-12-22T22:30:00Z")):
            self.assertEqual(self.warm(FakeGitHub(families=(), runs=[r]))[1], 0)

    def test_the_families_and_keys_are_the_ones_ci_light_saves(self):
        saved = re.findall(r"actions/cache/save@.*?\n\s+key: (\S.*?)\n", LIGHT, re.S)
        want = set()
        for key in saved:
            shards = "123" if "matrix.shard" in key else " "
            want |= {key.replace("${{ matrix.shard }}", s) for s in shards}
        suffix = "-${{ runner.os }}-go${{ env.GO_VERSION }}-${{ hashFiles('go.sum') }}-${{ steps.cache-date.outputs.date }}"
        self.assertEqual({f + suffix for f in wm.FAMILIES}, want)
        self.assertRegex(wm.go_version(LIGHT), r"^1\.\d+")

    def test_hash_files_matches_github(self):
        # A cache key GitHub computed for main's go.sum has this shape:
        # sha256 over the raw digest, not over its hex form.
        import hashlib
        self.assertEqual(wm.hash_files(b"x"), hashlib.sha256(hashlib.sha256(b"x").digest()).hexdigest())


if __name__ == "__main__":
    unittest.main()
