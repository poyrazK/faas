#!/usr/bin/env python3
"""Tests for the guest-escape event reader (ADR-20261110183000, amendment 2)."""

import importlib.machinery
import importlib.util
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


def event(policy, binary="/usr/bin/x", uid=0, cred_uid=None, **process):
    process.update(binary=binary, uid=uid, pid=7)
    if cred_uid is not None:
        process["process_credentials"] = {"uid": cred_uid, "euid": cred_uid}
    return {
        "process_kprobe": {
            "process": process,
            "parent": {"binary": "/usr/lib/systemd/systemd", "pid": 1},
            "policy_name": policy,
            "function_name": "f",
            "args": [{"file_arg": {"path": "/etc/faas/secrets/runtime.age"}}],
        },
        "time": "2026-12-31T00:00:00Z",
    }


class Classify(unittest.TestCase):
    def check(self, want, *args, **kwargs):
        self.assertEqual(want, MODULE.classify(event(*args, **kwargs), re.compile(READERS)))

    def test_jailer_uid_pages_whatever_the_program(self):
        for uid in (20000, 29999):
            self.check("tetragon_jailed_setuid_root", "faas-setuid-root", uid=uid)
            self.check("tetragon_jailed_secret_open", "faas-secret-open", "/usr/bin/python3", uid=uid)
            self.check("tetragon_jailed_secret_open", "faas-secret-open", "/proc/self/fd/9", uid=uid)

    def test_jailer_uid_taken_after_exec_counts(self):
        self.check("tetragon_jailed_setuid_root", "faas-setuid-root", uid=0, cred_uid=20001)

    def test_other_uids_asking_for_root_are_normal(self):
        for uid in (0, 988, 19999, 30000):
            self.check(None, "faas-setuid-root", "/usr/bin/sudo", uid=uid)

    def test_secret_readers(self):
        for exe in ("/usr/lib/systemd/systemd", "/proc/self/fd/9", "/opt/faas/current/bin/vmmd",
                    "/usr/bin/python3.12", "/usr/bin/lsattr", "/usr/bin/file"):
            self.check(None, "faas-secret-open", exe)
        for exe in ("/usr/bin/grep", "/usr/bin/cat", "/tmp/opt/faas/x", "/usr/bin/file2", ""):
            self.check("tetragon_secret_open", "faas-secret-open", exe)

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
                               str(self.dir / "position"), log=self.log.append)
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
        self.assertIn('faas_security_events_total{event="tetragon_jailed_setuid_root",host="bhs-3.faas",source="tetragon"} 1\n',
                      self.prom.read_text())
        self.assertIn("faas_tetragon_last_event_timestamp_seconds 1002\n", self.prom.read_text())
        self.assertEqual(1, len(self.log))
        self.assertNotIn("hunter2", self.log[0])

    def test_rotation_loses_nothing(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        self.append(self.jailed())
        os.rename(self.export, self.dir / "tetragon-old.log")
        self.append(self.jailed(), self.jailed())
        self.step(reader)
        self.assertEqual(3, reader.counts["tetragon_jailed_setuid_root"])

    def test_half_written_and_broken_lines(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        text = json.dumps(self.jailed())
        with open(self.export, "a") as f:
            f.write("not json\n[]\n" + text[:40])
        self.step(reader)
        self.assertEqual(0, sum(reader.counts.values()))
        with open(self.export, "a") as f:
            f.write(text[40:] + "\n")
        self.step(reader)
        self.assertEqual(1, reader.counts["tetragon_jailed_setuid_root"])

    def test_restart_reads_what_it_missed_and_counts_afresh(self):
        self.append()
        reader = self.reader()
        self.step(reader)
        self.append(self.jailed())
        self.step(reader)
        reader.close()
        self.assertFalse(self.prom.exists())
        self.append(event("faas-ptrace"))
        reader = self.reader()
        self.step(reader)
        self.assertEqual({"tetragon_ptrace": 1}, dict(reader.counts))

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
        self.assertFalse(self.prom.exists())


class Contract(unittest.TestCase):
    def test_reader_lists_are_equal(self):
        self.assertEqual(READERS, scalar(ROLES / "alloy/defaults/main.yml", "alloy_security_tetragon_secret_reader_exes"))

    def test_events_are_alloys_and_every_one_has_an_alert(self):
        ours = set(re.findall(r'return "(tetragon_\w+)"', SCRIPT.read_text()))
        alloy = set(re.findall(r'template = "(tetragon_\w+)"', (ROLES / "alloy/templates/config.alloy.j2").read_text()))
        self.assertEqual(alloy, ours)
        rules = (ROLES / "prometheus/files/faas.rules.yml").read_text()
        alerted = set("|".join(re.findall(r'faas_security_events_total\{event=~"([a-z_|]+)"', rules)).split("|"))
        self.assertLessEqual(ours, alerted)


if __name__ == "__main__":
    unittest.main()
