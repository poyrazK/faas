#!/usr/bin/env python3
"""Tests for the guest-escape event reader (ADR-20261110183000, amendment 2)."""

import gzip
import importlib.machinery
import importlib.util
import itertools
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import tempfile
import time
import unittest
import unittest.mock


ROOT = Path(__file__).resolve().parents[2]
ROLES = ROOT / "deploy/ansible/roles"
SCRIPT = ROLES / "tetragon/files/faas-tetragon-events"
LOADER = importlib.machinery.SourceFileLoader("faas_tetragon_events", str(SCRIPT))
SPEC = importlib.util.spec_from_loader(LOADER.name, LOADER)
MODULE = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = MODULE
sys.dont_write_bytecode = True
LOADER.exec_module(MODULE)


def scalar(path, key):
    match = re.search(r"(?m)^%s: '(.*)'$" % key, path.read_text())
    return match.group(1)


READERS = scalar(ROLES / "tetragon/defaults/main.yml", "tetragon_secret_reader_exes")


NANOS = itertools.count()


def event(policy, binary="/usr/bin/x", uid=0, now_uid=None, parent=None, **process):
    process.update(binary=binary, uid=uid, pid=7)
    now_uid = uid if now_uid is None else now_uid
    return {
        "process_kprobe": {
            "process": process,
            "parent": parent or {"binary": "/usr/lib/systemd/systemd", "pid": 1},
            "policy_name": policy,
            "function_name": "f",
            "data": [{"uint_arg": now_uid, "label": "uid"}, {"uint_arg": now_uid, "label": "euid"}],
            "args": [{"file_arg": {"path": "/etc/faas/secrets/runtime.age"}}],
        },
        "time": "2026-12-31T00:00:00.%09dZ" % next(NANOS),
    }


class Classify(unittest.TestCase):
    def check(self, want, *args, **kwargs):
        self.assertEqual(want, MODULE.classify(event(*args, **kwargs), re.compile(READERS)))

    def test_jailer_uid_pages_whatever_the_program(self):
        for uid in (20000, 29999, 30000, 39999):
            self.check("tetragon_jailed_setuid_root", "faas-setuid-root", uid=uid)
            self.check("tetragon_jailed_secret_open", "faas-secret-open", "/usr/bin/python3", uid=uid)
            self.check("tetragon_jailed_secret_open", "faas-secret-open", "/proc/self/fd/9", uid=uid)

    def test_jailer_uid_taken_after_exec_counts(self):
        # Tetragon's process record still says 0 then, its credentials too.
        old = {"uid": 0, "euid": 0}
        self.check("tetragon_jailed_setuid_root", "faas-setuid-root", now_uid=20001, process_credentials=old)
        self.check("tetragon_jailed_secret_open", "faas-secret-open", "/usr/bin/python3", now_uid=20001, process_credentials=old)

    def test_process_tetragon_does_not_know(self):
        def classify(policy, data):
            body = {"process_kprobe": {"process": {"pid": 7}, "policy_name": policy, "data": data}}
            return MODULE.classify(body, re.compile(READERS))
        self.assertEqual("tetragon_jailed_setuid_root", classify("faas-setuid-root", [{"uint_arg": 20001, "label": "uid"}]))
        self.assertIsNone(classify("faas-setuid-root", [{"uint_arg": 0, "label": "uid"}]))
        self.assertEqual("tetragon_events_dropped", classify("faas-setuid-root", None))

    def test_other_uids_asking_for_root_are_normal(self):
        for uid in (0, 988, 19999, 40000):
            self.check(None, "faas-setuid-root", "/usr/bin/sudo", uid=uid)

    def test_secret_readers(self):
        for exe in ("/usr/lib/systemd/systemd", "/opt/faas/current/bin/vmmd", "/usr/bin/python3.12"):
            self.check(None, "faas-secret-open", exe)
        for exe in ("/usr/bin/grep", "/usr/bin/cat", "/tmp/opt/faas/x", "/usr/bin/file2", ""):
            self.check("tetragon_secret_open", "faas-secret-open", exe)

    def test_executor_and_ansible_tools_need_their_context(self):
        fd, no_login = "/proc/self/fd/9", 4294967295
        executor = dict(uid=0, auid=no_login, arguments="--deserialize 119 --log-level info")
        self.check(None, "faas-secret-open", fd, **executor)
        self.check(None, "faas-secret-open", fd, parent={"binary": fd, "pid": 900}, **executor)
        ansible = {"binary": "/usr/bin/python3", "pid": 900}
        self.check(None, "faas-secret-open", "/usr/bin/lsattr", parent=ansible, arguments="-vd /etc/faas/secrets/x")
        self.check(None, "faas-secret-open", "/usr/bin/file", parent=ansible, arguments="--mime-type --mime-encoding x")
        for exe, kw in (
            (fd, dict(executor, arguments="")),
            (fd, dict(executor, auid=1000)),
            (fd, dict(executor, uid=988)),
            (fd, dict(executor, parent={"binary": "/usr/bin/bash", "pid": 900})),
            ("/usr/bin/file", dict(parent=ansible, arguments="-f /etc/faas/secrets/x")),
            ("/usr/bin/file", dict(arguments="--mime-type x")),
            ("/usr/bin/lsattr", dict(parent={"binary": "/usr/bin/bash", "pid": 900})),
        ):
            self.check("tetragon_secret_open", "faas-secret-open", exe, **kw)

    def test_dropped_events(self):
        self.assertEqual("tetragon_events_dropped", MODULE.classify(
            {"rate_limit_info": {"number_of_dropped_process_events": "112"}}, re.compile(READERS)))

    def test_module_load_and_ptrace(self):
        self.check("tetragon_module_load", "faas-module-load")
        self.check("tetragon_ptrace", "faas-ptrace")

    def test_unknown_shapes(self):
        for body in ({}, {"process_kprobe": None}, {"process_kprobe": {"policy_name": "faas-secret-open", "process": None}}):
            self.assertIn(MODULE.classify(body, re.compile(READERS)), (None, "tetragon_secret_open"))


class Follow(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        self.export = self.dir / "tetragon.log"
        self.prom = self.dir / "out.prom"
        self.log = []
        self.now = 1000

    def reader(self):
        reader = MODULE.Reader(str(self.export), str(self.prom), "bhs-3.faas", READERS,
                               str(self.dir / "position"), log=self.log.append, now=lambda: self.now)
        self.addCleanup(lambda: reader.follower.handle and reader.follower.handle.close())
        return reader

    def append(self, *events, end="\n"):
        with open(self.export, "a") as f:
            f.write("".join(json.dumps(e) + end for e in events))

    def step(self, reader):
        self.now += 1
        reader.step(self.now)

    jailed = staticmethod(lambda: event("faas-setuid-root", uid=20000, arguments="--token hunter2"))

    def test_history_is_not_news_and_new_events_are_written_at_once(self):
        self.append(self.jailed())
        reader = self.reader()
        self.step(reader)
        self.assertNotIn("faas_security_events_total", self.prom.read_text())
        self.append(self.jailed())
        self.step(reader)
        self.assertIn('faas_security_events_total{event="tetragon_jailed_setuid_root",host="bhs-3.faas",source="tetragon",start="1000"} 1\n',
                      self.prom.read_text())
        self.assertIn("faas_tetragon_last_event_timestamp_seconds 1002\n", self.prom.read_text())
        self.assertEqual(1, len(self.log))
        self.assertNotIn("hunter2", self.log[0])

    def test_rotation_loses_nothing(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        self.append(self.jailed())
        self.rotate()
        self.append(self.jailed(), self.jailed())
        self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 3}, dict(reader.counts))

    def test_half_written_and_broken_lines(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        text = json.dumps(self.jailed())
        with open(self.export, "a") as f:
            f.write("not json\n[]\n\n" + text[:40])
        self.step(reader)
        self.assertEqual({"tetragon_events_dropped": 2}, dict(reader.counts))
        with open(self.export, "a") as f:
            f.write(text[40:] + "\n")
        self.step(reader)
        self.assertEqual(1, reader.counts["tetragon_jailed_setuid_root"])

    def test_event_after_a_write_cut_short_counts(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        with open(self.export, "a") as f:
            f.write(json.dumps(event("faas-ptrace"))[:90])
        self.append(self.jailed())
        self.step(reader)
        self.assertEqual({"tetragon_events_dropped": 1, "tetragon_jailed_setuid_root": 1}, dict(reader.counts))

    def stop(self, reader):
        reader.save(self.now)
        reader.follower.handle.close()

    def rotate(self, compress=True):
        # Tetragon's own name for a rotated export.
        time.sleep(0.003)
        at = time.time()
        stamp = time.strftime("%Y-%m-%dT%H-%M-%S", time.gmtime(at)) + ".%03d" % (at % 1 * 1000)
        backup = self.dir / ("tetragon-%s.log" % stamp)
        os.rename(self.export, backup)
        if compress:
            with gzip.open(str(backup) + ".gz", "wb") as f:
                f.write(backup.read_bytes())
            backup.unlink()

    def scraped(self):
        self.now += MODULE.SCRAPED_SECONDS

    def test_restart_reads_what_it_missed_and_counts_afresh(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        self.append(self.jailed())
        self.step(reader)
        self.scraped()
        self.stop(reader)
        self.assertIn("tetragon_jailed_setuid_root", self.prom.read_text())  # the last counts stay readable
        self.append(event("faas-ptrace"))
        reader = self.reader()
        self.step(reader)
        self.assertEqual({"tetragon_ptrace": 1}, dict(reader.counts))

    def test_event_counted_just_before_a_stop_is_counted_again(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        self.append(event("faas-ptrace"))
        self.step(reader)
        self.scraped()
        self.append(self.jailed(), event("faas-setuid-root"))
        self.step(reader)
        self.stop(reader)
        reader = self.reader()
        self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 1}, dict(reader.counts))

    def test_each_start_is_a_new_series(self):
        self.append()
        starts = set()
        for _ in range(2):
            reader = self.reader()
            self.step(reader)
            self.append(self.jailed())
            self.step(reader)
            starts.add(re.search(r'start="(\d+)"', self.prom.read_text()).group(1))
            self.scraped()
            self.stop(reader)
        self.assertEqual(2, len(starts))

    def test_rotations_while_down_lose_nothing(self):
        for compress in (True, False):
            with self.subTest(compress=compress):
                self.setUp()
                self.append(event("faas-setuid-root"))
                reader = self.reader()
                self.step(reader)
                self.stop(reader)
                for _ in range(2):
                    self.append(self.jailed())
                    time.sleep(0.005)
                    self.rotate(compress)
                self.append(self.jailed())
                reader = self.reader()
                self.step(reader)
                self.assertEqual({"tetragon_jailed_setuid_root": 3}, dict(reader.counts))
                self.append(event("faas-ptrace"))
                self.step(reader)
                self.assertEqual(1, reader.counts["tetragon_ptrace"])

    def test_more_rotations_than_backups_while_down(self):
        self.append(*[event("faas-setuid-root")] * 9)
        reader = self.reader()
        self.step(reader)
        self.stop(reader)
        for _ in range(4):
            self.rotate()
            self.append(self.jailed(), event("faas-setuid-root"))
        min(self.dir.glob("tetragon-*")).unlink()  # the one the position is in
        reader = self.reader()
        self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 4, "tetragon_events_dropped": 1}, dict(reader.counts))

    def test_rotated_export_is_finished_without_a_live_one(self):
        self.append(event("faas-setuid-root"))
        reader = self.reader()
        self.step(reader)
        for _ in range(2):
            self.append(self.jailed())
            self.rotate()
        self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 2}, dict(reader.counts))

    def test_position_in_an_empty_export_that_is_gone(self):
        self.append(event("faas-setuid-root"))
        self.rotate()
        self.append()
        reader = self.reader()
        self.step(reader)
        self.stop(reader)
        for _ in range(4):
            self.append(self.jailed())
            self.rotate()
        for backup in sorted(self.dir.glob("tetragon-*"))[:2]:
            backup.unlink()
        reader = self.reader()
        self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 3, "tetragon_events_dropped": 1}, dict(reader.counts))

    def test_rotation_and_compression_during_catch_up(self):
        self.append(event("faas-setuid-root"))
        reader = self.reader()
        self.step(reader)
        self.stop(reader)
        for _ in range(2):
            self.append(self.jailed())
            self.rotate(compress=False)
        self.append(self.jailed())
        reader = self.reader()
        with unittest.mock.patch.object(MODULE, "STEP_SECONDS", 0):
            self.now += 1
            self.assertTrue(reader.step(self.now))  # one line, then a write
            self.assertIn("} 1\n", self.prom.read_text())
            for backup in list(self.dir.glob("tetragon-*.log")):
                with gzip.open(str(backup) + ".gz", "wb") as f:
                    f.write(backup.read_bytes())
                backup.unlink()
            self.rotate()
            self.append(self.jailed())
            for _ in range(9):
                self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 4}, dict(reader.counts))

    def test_backlog_in_parts_survives_a_stop(self):
        self.append(event("faas-setuid-root"))
        reader = self.reader()
        self.step(reader)
        self.stop(reader)
        self.append(*[event("faas-setuid-root") for _ in range(5)], self.jailed())
        with unittest.mock.patch.object(MODULE, "STEP_SECONDS", 0):
            reader = self.reader()
            for _ in range(3):
                self.step(reader)
            self.stop(reader)
            before = reader.follower.saved
            reader = self.reader()
            self.step(reader)
            self.assertGreater(reader.follower.position()[1], before[1])
            for _ in range(5):
                self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 1}, dict(reader.counts))

    def test_older_backups_are_not_read_again(self):
        self.append(self.jailed())
        self.rotate()
        time.sleep(0.005)
        self.append()
        reader = self.reader()
        self.step(reader)
        self.stop(reader)
        reader = self.reader()
        self.step(reader)
        self.assertEqual({}, dict(reader.counts))

    def test_truncation_is_reported_and_reading_goes_on(self):
        self.append(*[event("faas-setuid-root")] * 50)
        reader = self.reader()
        self.step(reader)
        os.truncate(self.export, 0)
        self.append(self.jailed())
        self.step(reader)
        want = {"tetragon_jailed_setuid_root": 1, "tetragon_events_dropped": 1}
        self.assertEqual(want, dict(reader.counts))
        # Stopped before a scrape, the next start reports both again.
        self.stop(reader)
        reader = self.reader()
        self.step(reader)
        self.assertEqual(want, dict(reader.counts))
        self.scraped()
        self.stop(reader)
        reader = self.reader()
        self.step(reader)
        self.assertEqual({}, dict(reader.counts))

    def test_broken_position_or_backup_is_reported(self):
        for broken in ("", "nonsense", "[1]"):
            with self.subTest(broken=broken):
                self.setUp()
                self.append(self.jailed())
                (self.dir / "position").write_text(broken)
                for _ in range(2):  # reported again until it was scraped
                    reader = self.reader()
                    self.step(reader)
                    self.assertEqual({"tetragon_jailed_setuid_root": 1, "tetragon_events_dropped": 1}, dict(reader.counts))
                    self.stop(reader)
        self.scraped()
        self.stop(self.settled(reader))
        self.rotate()
        backup = next(self.dir.glob("tetragon-*.log.gz"))
        whole = backup.read_bytes()
        for damaged in (b"not gzip", whole[:-20], whole[:20] + b"\xff" * 40 + whole[60:]):
            with self.subTest(damaged=damaged[:9]):
                backup.write_bytes(damaged)
                self.export.write_text("")
                self.append(self.jailed())
                reader = self.reader()
                self.step(reader)
                self.assertEqual({"tetragon_jailed_setuid_root": 1, "tetragon_events_dropped": 1}, dict(reader.counts))

    def settled(self, reader):
        reader.follower.handle = open(self.export, "rb")
        reader.follower.handle.seek(0, os.SEEK_END)
        return reader

    def test_missing_export_goes_silent_not_fresh(self):
        reader = self.reader()
        started = reader.last_event
        self.step(reader)
        self.step(reader)
        self.assertIn("faas_tetragon_last_event_timestamp_seconds %d\n" % started, self.prom.read_text())
        # An export created after the reader is all new.
        self.append(self.jailed())
        self.step(reader)
        self.assertEqual(1, reader.counts["tetragon_jailed_setuid_root"])

    def test_an_export_created_between_two_starts_is_all_new(self):
        reader = self.reader()
        self.step(reader)
        reader.save(self.now)
        self.append(self.jailed())
        reader = self.reader()
        self.step(reader)
        self.assertEqual({"tetragon_jailed_setuid_root": 1}, dict(reader.counts))

    def test_service_stops_cleanly(self):
        self.append()
        env = dict(os.environ, FAAS_TETRAGON_EXPORT=str(self.export), FAAS_TETRAGON_TEXTFILE=str(self.prom),
                   FAAS_TETRAGON_HOST="h", FAAS_TETRAGON_READER_EXES=READERS, STATE_DIRECTORY=str(self.dir))
        env.pop("NOTIFY_SOCKET", None)
        process = subprocess.Popen([sys.executable, str(SCRIPT)], env=env)
        self.addCleanup(process.kill)
        deadline = time.time() + 20
        while not self.prom.exists() and time.time() < deadline:
            time.sleep(0.05)
        self.assertTrue(self.prom.exists())
        process.send_signal(signal.SIGTERM)
        self.assertEqual(0, process.wait(timeout=20))
        self.assertTrue((self.dir / "position").exists())


class Contract(unittest.TestCase):
    def test_alloys_list_is_ours_plus_the_bare_paths_judged_by_context(self):
        alloy = scalar(ROLES / "alloy/defaults/main.yml", "alloy_security_tetragon_secret_reader_exes")
        self.assertEqual(set(READERS.split("|")) | {"/proc/self/fd/[0-9]+", "/usr/bin/lsattr", "/usr/bin/file"}, set(alloy.split("|")))

    def test_jailed_uids_are_pkg_fcvms(self):
        self.assertEqual((20000, 39999), (MODULE.JAILED_UID_MIN, MODULE.JAILED_UID_MAX))
        self.assertIn('[23][0-9]{4}', (ROLES / "alloy/templates/config.alloy.j2").read_text())

    def test_events_are_alloys_and_every_one_has_an_alert(self):
        ours = set(re.findall(r'return "(tetragon_\w+)"', SCRIPT.read_text()))
        alloy = set(re.findall(r'template = "(tetragon_\w+)"', (ROLES / "alloy/templates/config.alloy.j2").read_text()))
        self.assertEqual(alloy, ours)
        rules = (ROLES / "prometheus/files/faas.rules.yml").read_text()
        alerted = set("|".join(re.findall(r'faas_security_events_total\{event=~"([a-z_|]+)"', rules)).split("|"))
        self.assertLessEqual(ours, alerted)


if __name__ == "__main__":
    unittest.main()
