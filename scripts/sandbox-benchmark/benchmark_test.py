#!/usr/bin/env python3
"""Tests of the benchmark, without a network or any vendor's SDK."""
import contextlib
import io
import json
import os
import re
import subprocess
import tempfile
import threading
import unittest
from unittest import mock

import benchmark
import providers


class Fake:
    """A service that keeps count of its sandboxes. fails: call -> errors left."""

    def __init__(self, name="fake", fails=None, answer=None, forgets=False):
        self.name, self.fails, self.wrong, self.forgets = name, dict(fails or {}), answer, forgets
        self.live, self.made, self.most, self.kept = set(), 0, 0, {}
        self.lock = threading.Lock()

    def step(self, call):
        with self.lock:
            if self.fails.get(call, 0) > 0:
                self.fails[call] -= 1
                raise RuntimeError(f"{call} refused for key sk-secret")

    def create(self, persistent=False):
        self.step("create")
        with self.lock:
            self.made += 1
            self.live.add(self.made)
            self.most = max(self.most, len(self.live))
            return self.made

    def run(self, box, command):
        self.step("run")
        if m := re.fullmatch(r"echo \$\(\((\d+) \+ (\d+)\)\)", command):
            return self.wrong or f"{int(m[1]) + int(m[2])}\n"
        if m := re.match(r"echo (\w+) > ", command):
            self.kept[box] = m[1]
            return "42\n"
        if command.startswith("cat"):
            return "" if self.forgets else self.kept[box] + "\nrunning\n"
        return "2\n1048576\n"

    def pause(self, box):
        self.step("pause")
        return box

    def resume(self, box):
        self.step("resume")
        return box

    def delete(self, box):
        self.step("delete")
        with self.lock:
            self.live.discard(box)

    def box_id(self, box):
        return f"box-{box}"


def bench(*fakes):
    return benchmark.Run({f.name: f for f in fakes}, log=lambda line: None)


class BenchmarkTest(unittest.TestCase):
    def setUp(self):
        patch = mock.patch.object(benchmark.time, "sleep")
        patch.start()
        self.addCleanup(patch.stop)

    def test_measures_everything_and_deletes_it(self):
        a, b = Fake("a"), Fake("b")
        r = bench(a, b)
        shapes = r.all(3, 2, 4, 2, seed=1)
        self.assertEqual(shapes, {n: {"cpus": 2, "memory_mb": 1024} for n in "ab"})
        for f in (a, b):
            mine = [s for s in r.samples if s["provider"] == f.name]
            self.assertEqual([sum(s["kind"] == k for s in mine) for k in ("start", "resume", "burst")], [3, 2, 8])
            self.assertTrue(all(s["ok"] for s in mine), mine)
            self.assertEqual((f.made, f.live), (1 + 3 + 2 + 8, set()))
        self.assertEqual(r.leaked, [])

    def test_same_seed_same_order(self):
        def order(seed):
            r = bench(Fake("a"), Fake("b"), Fake("c"))
            r.all(6, 0, 0, 0, seed)
            return [s["provider"] for s in r.samples]
        self.assertEqual(order(7), order(7))
        self.assertNotEqual(order(7), order(8))

    def test_failures_are_kept_and_never_retried(self):
        for call, kind in (("create", "start"), ("run", "start"), ("pause", "resume"), ("resume", "resume")):
            f = Fake(fails={call: 1})
            r = bench(f)
            for attempt in (1, 2):
                getattr(r, kind)(f, attempt)
            self.assertEqual([s["ok"] for s in r.samples], [False, True], call)
            self.assertEqual(f.live, set(), call)

    def test_a_wrong_answer_or_a_lost_file_is_a_failure(self):
        r = bench(wrong := Fake(answer="7\n"))
        r.start(wrong, 1)
        r.resume(Fake("forgetful", forgets=True), 1)
        self.assertEqual([s["ok"] for s in r.samples], [False, False])
        self.assertIn("did not survive", r.samples[1]["error"])

    def test_a_process_that_did_not_survive_is_not_a_failed_resume(self):
        class Shell(Fake):
            """Runs the command, and raises on a bad exit code as the SDKs do."""

            def run(self, box, command):
                if command.startswith("echo"):
                    self.kept[box] = command.split()[1]
                    with open(os.path.join(d, "kept"), "w", encoding="utf-8") as f:
                        f.write(self.kept[box] + "\n")
                    return f"{pid}\n"
                return subprocess.run(["sh", "-c", command], cwd=d, check=True, capture_output=True, text=True, timeout=10).stdout

        gone = subprocess.Popen(["true"])
        gone.wait()
        kept = subprocess.Popen(["sleep", "86400"])
        self.addCleanup(kept.wait)
        self.addCleanup(kept.kill)
        # This test's own process stands for one that got the number later.
        for pid, alive in ((kept.pid, True), (gone.pid, False), (os.getpid(), False)):
            with tempfile.TemporaryDirectory() as d:
                r = bench(f := Shell())
                r.resume(f, 1)
            self.assertEqual((r.samples[0]["ok"], r.samples[0].get("process_kept")), (True, alive), r.samples)

    def test_counts_creates_that_may_have_left_a_sandbox(self):
        r = bench(f := Fake(fails={"create": 2}))
        r.start(f, 1)
        r.resume(f, 1)
        self.assertEqual(r.unsure, {"fake": 2})

    def test_an_unwritable_file_stops_it_before_it_spends(self):
        with tempfile.TemporaryDirectory() as d:
            code, _, _, fake = self.command("--yes", "--out", os.path.join(d, "none", "r.json"))
        self.assertIn("cannot write", code)
        self.assertEqual(fake.made, 0)

    def test_an_interrupted_run_says_so(self):
        with tempfile.TemporaryDirectory() as d, mock.patch.object(benchmark.Run, "all", side_effect=KeyboardInterrupt):
            code, out, _, _ = self.command("--yes", "--out", os.path.join(d, "r.json"))
        self.assertEqual(code, 1)
        self.assertIn("Incomplete: this run was interrupted", out)

    def test_reports_what_it_could_not_delete(self):
        f = Fake(fails={"delete": 2})
        r = bench(f)
        r.start(f, 1)
        self.assertEqual((r.samples[0]["ok"], r.leaked[0]["sandbox"]), (True, "box-1"))

    def test_errors_hold_no_keys(self):
        with mock.patch.dict(os.environ, {"E2B_API_KEY": "sk-secret"}):
            self.assertEqual(benchmark.clean(RuntimeError("bad\n key sk-secret")), "RuntimeError: bad key [key]")

    def test_statistics(self):
        self.assertEqual([benchmark.percentile(range(1, 21), p) for p in (50, 95, 100)], [10, 19, 20])
        self.assertEqual(benchmark.percentile([5], 95), 5)
        low, high = benchmark.wilson(30, 30)
        self.assertTrue(88 < low < 89 and high == 100, (low, high))
        few = benchmark.summary([{"ok": True, "ms": 10}, {"ok": False, "ms": 99999, "error": "x"}])
        self.assertEqual((few["succeeded"], few["attempts"], few["p50_ms"], few["p95_ms"]), (1, 2, 10, None))
        self.assertIsNone(benchmark.summary([{"ok": False, "ms": 1, "error": "x"}])["p50_ms"])

    def command(self, *args, fake=None):
        """main() with one fake service in place of gregale."""
        fake = fake or Fake("gregale")
        adapter = mock.Mock(return_value=fake, package="pip", key="GREGALE_API_KEY", settings=())
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.dict(providers.PROVIDERS, {"gregale": adapter}), mock.patch.dict(os.environ, {"GREGALE_API_KEY": "k"}), \
                mock.patch.object(benchmark.metadata, "version", return_value="1.0"), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                code = benchmark.main(["run", "--providers", "gregale", "--location", "here", *args])
            except SystemExit as stop:
                code = stop.code
        return code, out.getvalue(), err.getvalue(), fake

    def test_asks_before_it_spends(self):
        code, _, _, fake = self.command()
        self.assertIn("creates 81 sandboxes", code)
        code, _, _, _ = self.command("--yes", "--starts", "100", fake=fake)
        self.assertIn("over --max-sandboxes", code)
        self.assertEqual(fake.made, 0)

    def test_run_and_report(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "r.json")
            code, out, _, _ = self.command("--yes", "--starts", "20", "--resumes", "1", "--burst-size", "2", "--burst-rounds", "1", "--out", path,
                                           fake=Fake("gregale", fails={"resume": 1}))
            self.assertEqual(code, 0)
            with open(path, encoding="utf-8") as f:
                result = json.load(f)
        self.assertEqual(len(result["samples"]), 23)
        self.assertEqual(out.strip(), benchmark.report(result).strip())
        for want in ("from here", "| gregale | 20/20 |", "| gregale | 0/1 |", "of 2 at once", "## Failures"):
            self.assertIn(want, out)

    def test_missing_setup_is_named(self):
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(providers.missing(providers.E2B), "set E2B_API_KEY")
            self.assertEqual(providers.missing(providers.Vercel), "set VERCEL_TOKEN and VERCEL_TEAM_ID and VERCEL_PROJECT_ID")

    def vercel(self, *states):
        """The Vercel adapter on a fake SDK whose session goes through states."""
        states = list(states)
        session = mock.Mock(status=states.pop(0) if states else "stopped")
        session.refresh.side_effect = lambda: setattr(session, "status", states.pop(0))
        box = mock.Mock(current_session=session)
        box.stop.return_value = box
        adapter = providers.Vercel.__new__(providers.Vercel)
        adapter.sdk, adapter.resources = mock.Mock(), None
        adapter.sdk.create_sandbox.return_value = box
        return adapter, box

    def test_vercel_keeps_files_only_for_resume(self):
        adapter, _ = self.vercel()
        adapter.create()
        self.assertEqual(adapter.sdk.create_sandbox.call_args.kwargs["persistent"], False)
        adapter.create(persistent=True)
        kwargs = adapter.sdk.create_sandbox.call_args.kwargs
        self.assertTrue(kwargs["persistent"])
        self.assertEqual(kwargs["snapshot_expiration"].days, 1)

    def test_vercel_pause_waits_until_the_files_are_saved(self):
        adapter, box = self.vercel("stopping", "snapshotting", "stopped")
        with mock.patch.object(providers.time, "sleep"):
            self.assertIs(adapter.pause(box), box)
        self.assertEqual(box.current_session.refresh.call_count, 2)
        adapter, box = self.vercel("stopping", "failed")
        with mock.patch.object(providers.time, "sleep"), self.assertRaisesRegex(RuntimeError, "failed"):
            adapter.pause(box)

    def test_a_call_without_an_answer_ends(self):
        release = threading.Event()
        self.addCleanup(release.set)
        adapter, box = self.vercel()
        adapter.sdk.create_sandbox.side_effect = lambda **_: release.wait(30)
        with mock.patch.object(providers, "CREATE_TIMEOUT_SEC", 0.05), self.assertRaises(TimeoutError):
            adapter.create()
        with self.assertRaisesRegex(ValueError, "refused"):
            providers.within(5, mock.Mock(side_effect=ValueError("refused")))


if __name__ == "__main__":
    unittest.main()
