#!/usr/bin/env python3
"""Tests for run-native-summary.py (ADR-171 amendment 1)."""
import hashlib
import importlib.util
import json
import os
import tempfile
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location("summary", Path(__file__).with_name("run-native-summary.py"))
summary = importlib.util.module_from_spec(spec)
spec.loader.exec_module(summary)

RUN = "0b6a3d1e-6a39-4c55-9a51-{:012d}"
FIXTURE_RUNS = {"TestSourceNativeRecoveryMetal": 11, "TestSourceTemplateClonesMetal": 9, "TestSourceWarmRestoreOOMMetal": 7}


def event(test, action, output=""):
    e = {"Package": summary.SOURCE, "Test": test, "Action": action}
    if output:
        e["Output"] = output
    return json.dumps(e)


class Evidence:
    def __init__(self, tmp):
        self.root = Path(tmp) / "evidence"
        self.bin = Path(tmp) / "bin"
        self.root.mkdir()
        self.bin.mkdir()
        self.artifacts = {}
        for name in summary.ARTIFACTS:
            path = self.bin / name
            path.write_bytes(("artifact " + name).encode())
            self.artifacts[name] = str(path)
        lines, run = [], 0
        for fixture, count in FIXTURE_RUNS.items():
            for _ in range(count):
                lines.append(event(fixture + "/case", "output", f"    x.go:1: wake witness: run={RUN.format(run)} method=restore jail_uid=20001 kvm_only_device=true\n"))
                run += 1
            lines.append(event(fixture + "/payload_erasure", "output",
                               f"    x.go:2: settlement witness: customer_runs={count} usage_entries_per_run=1 retained_payload_rows=0 template_account_runs=0 pre_teardown_leakcheck=pass\n"))
        for stage in ("flight", "pristine", "paused", "memory_published", "complete"):
            lines.append(event("TestSourceNativeRecoveryMetal/crash_" + stage, "output",
                               f"    x.go:3: native recovery witness: phase={stage} physical_retired=true catalog_ready=false orphan_collected=true cold_fallback=true post_capture_crash_leakcheck=pass\n"))
        lines.append(event("TestSourceNativeRecoveryMetal/running_vmmd", "output", "    x.go:4: native recovery witness: phase=running_vmmd guest_executions=1\n"))
        for test in ["TestSourceNativeRecoveryMetal/crash_before_boot", "TestSourceTemplateClonesMetal/four_live_clones_are_isolated"]:
            lines.append(event(test, "pass"))
        self.write("template-clones.jsonl", "\n".join(lines) + "\n")
        self.write("process-exits.json", json.dumps({"native_recovery": 0, "leakcheck_before": 0, "leakcheck_after": 0}))
        self.write("artifacts.sha256", "".join(f"{summary.sha256(p)}  {p}\n" for p in self.artifacts.values()))
        self.write_report()

    def write(self, name, text):
        (self.root / name).write_text(text)

    def make_split(self, fault_vmmd="e" * 64, native_release_runs=6):
        """ADR-171 amendment 3: release log without checkpoints, fault log with them."""
        lines = (self.root / "template-clones.jsonl").read_text().splitlines()
        native = [l for l in lines if "TestSourceNativeRecoveryMetal" in l]
        release = [l for l in lines if "TestSourceNativeRecoveryMetal" not in l]
        for run in range(native_release_runs):
            release.append(event("TestSourceNativeRecoveryMetal/case", "output", f"    x.go:1: wake witness: run={RUN.format(100 + run)} method=restore jail_uid=20001 kvm_only_device=true\n"))
        release.append(event("TestSourceNativeRecoveryMetal/payload_erasure", "output",
                             f"    x.go:2: settlement witness: customer_runs={native_release_runs} usage_entries_per_run=1 retained_payload_rows=0 template_account_runs=0 pre_teardown_leakcheck=pass\n"))
        self.write("template-clones.jsonl", "\n".join(release) + "\n")
        self.write("fault-injection.jsonl", "\n".join(native) + "\n")
        self.write("fault-injection-vmmd.sha256", fault_vmmd + "  (fault-injection)\n")
        self.write("process-exits.json", json.dumps({"native_recovery": 0, "leakcheck_before": 0, "leakcheck_after": 0, "fault_injection": 0}))
        self.write_report(release_binaries=True)

    def write_report(self, **override):
        report = {"schema": summary.FUNCTIONAL_SCHEMA, "functional_pass": True, "source_recovery_profile": summary.PROFILE,
                  "source": {"snapshot_commit": "a" * 40}, "host": {"architecture": "x86_64", "kvm": True, "virtualization": "amazon"},
                  "sha256": {n: summary.sha256(self.root / n) for n in ("template-clones.jsonl", "process-exits.json", "fault-injection.jsonl", "fault-injection-vmmd.sha256") if (self.root / n).exists()}, "limits": ["x"]}
        report.update(override)
        self.write("report.json", json.dumps(report))


class SummaryTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.ev = Evidence(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def build(self):
        return summary.build(self.ev.root, self.ev.artifacts)

    def test_counts_come_from_witnesses(self):
        got = self.build()
        self.assertEqual(got["schema"], summary.SCHEMA)
        self.assertFalse(got["bare_metal_host"])
        self.assertFalse(got["p0_3_complete"])
        self.assertFalse(got["runtime_release_eligibility"])
        self.assertEqual(got["execution_ledger_assertions"], {
            "total_customer_runs": 27, "native_recovery_customer_runs": 11, "template_cohort_customer_runs": 9,
            "warm_oom_customer_runs": 7, "usage_entries_per_customer_run": 1, "retained_payload_rows": 0, "template_account_runs": 0})
        self.assertEqual(got["native_kvm_only_device_receipts"], 27)
        self.assertEqual(got["post_capture_crash_leakchecks"], 5)
        self.assertEqual(got["pre_teardown_leakchecks"], 3)
        self.assertEqual(got["release_artifact_sha256"]["vmmd"], hashlib.sha256(b"artifact vmmd").hexdigest())
        self.assertIn("TestSourceNativeRecoveryMetal/crash_before_boot", got["checks"]["template-clones"]["passed_tests"])

    def test_untested_artifact_is_refused(self):
        Path(self.ev.artifacts["vmmd"]).write_bytes(b"a different release build")
        with self.assertRaisesRegex(summary.SummaryError, "vmmd: .* not a file the cohort ran"):
            self.build()

    def test_symlink_artifact_is_refused(self):
        link = Path(self.tmp.name) / "vmmd-link"
        os.symlink(self.ev.artifacts["vmmd"], link)
        self.ev.artifacts["vmmd"] = str(link)
        with self.assertRaisesRegex(summary.SummaryError, "not a symlink"):
            self.build()

    def test_logs_must_be_the_ones_the_verdict_judged(self):
        with open(self.ev.root / "template-clones.jsonl", "a") as f:
            f.write(event("TestSourceWarmRestoreOOMMetal/x", "pass") + "\n")
        with self.assertRaisesRegex(summary.SummaryError, "differs from the verdict"):
            self.build()

    def test_missing_settlement_witness_is_refused(self):
        text = (self.ev.root / "template-clones.jsonl").read_text().splitlines()
        kept = [l for l in text if not ("settlement witness" in l and "TestSourceWarmRestoreOOMMetal" in l)]
        self.ev.write("template-clones.jsonl", "\n".join(kept) + "\n")
        self.ev.write_report()
        with self.assertRaisesRegex(summary.SummaryError, "no settlement witness for TestSourceWarmRestoreOOMMetal"):
            self.build()

    def test_wake_without_kvm_only_device_is_not_a_receipt(self):
        text = (self.ev.root / "template-clones.jsonl").read_text().replace(
            f"run={RUN.format(0)} method=restore jail_uid=20001 kvm_only_device=true",
            f"run={RUN.format(0)} method=restore jail_uid=20001 kvm_only_device=false")
        self.ev.write("template-clones.jsonl", text)
        self.ev.write_report()
        self.assertEqual(self.build()["native_kvm_only_device_receipts"], 26)

    def test_functional_only_cohort_is_refused(self):
        self.ev.write_report(schema="gregale.run-template-clones-functional/v1", source_recovery_profile="journal_adoption_v7")
        with self.assertRaisesRegex(summary.SummaryError, "not a passing native-recovery cohort"):
            self.build()

    def test_split_evidence_reports_both_builds(self):
        self.ev.make_split()
        got = self.build()
        self.assertEqual(got["execution_ledger_assertions"]["native_recovery_customer_runs"], 6)
        self.assertEqual(got["execution_ledger_assertions"]["total_customer_runs"], 22)
        self.assertEqual(got["native_kvm_only_device_receipts"], 22)
        self.assertEqual(got["post_capture_crash_leakchecks"], 0)
        fault = got["fault_injection"]
        self.assertEqual(fault["vmmd_sha256"], "e" * 64)
        self.assertNotEqual(fault["vmmd_sha256"], got["release_artifact_sha256"]["vmmd"])
        self.assertEqual(fault["execution_ledger_assertions"]["customer_runs"], 11)
        self.assertEqual(fault["native_kvm_only_device_receipts"], 11)
        self.assertEqual(fault["post_capture_crash_leakchecks"], 5)
        self.assertEqual(fault["pre_teardown_leakchecks"], 1)
        self.assertIn("TestSourceNativeRecoveryMetal/crash_before_boot", fault["passed_tests"])
        self.assertEqual(got["process_exits"]["fault_injection"], 0)

    def test_split_refuses_release_vmmd_as_fault_build(self):
        self.ev.make_split(fault_vmmd=hashlib.sha256(b"artifact vmmd").hexdigest())
        with self.assertRaisesRegex(summary.SummaryError, "must not be the fault-injection build"):
            self.build()

    def test_split_fault_log_must_be_the_judged_one(self):
        self.ev.make_split()
        with open(self.ev.root / "fault-injection.jsonl", "a") as f:
            f.write(event("TestSourceNativeRecoveryMetal/x", "pass") + "\n")
        with self.assertRaisesRegex(summary.SummaryError, "fault-injection.jsonl differs"):
            self.build()

    def test_split_fault_vmmd_hash_must_be_the_judged_one(self):
        self.ev.make_split()
        self.ev.write("fault-injection-vmmd.sha256", "f" * 64 + "  (fault-injection)\n")
        with self.assertRaisesRegex(summary.SummaryError, "fault-injection-vmmd.sha256 differs"):
            self.build()

    def test_split_fault_vmmd_hash_required(self):
        self.ev.make_split(fault_vmmd="metal")
        with self.assertRaisesRegex(summary.SummaryError, "fault-injection vmmd hash missing"):
            self.build()

    def test_cli_rejects_unknown_artifact(self):
        with self.assertRaises(SystemExit):
            summary.main([str(self.ev.root), "--artifact", "vmmd-extra=/x"])


if __name__ == "__main__":
    unittest.main()
