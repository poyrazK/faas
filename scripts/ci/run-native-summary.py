#!/usr/bin/env python3
"""Build the native Run summary that `vmmd run-release preflight` reads.

ADR-171 amendment 1 (code-runs preview). The input is a passing
native-recovery cohort directory written by run-run-lifecycle-acceptance.sh
and the release artifacts a plan will pin. Every figure comes from the
cohort's own evidence: test events, witness lines the metal tests log after
their assertions pass, process exits and artifact hashes. Nothing is filled in
from expectations, and the summary never claims bare-metal qualification,
P0-3 completion or runtime release eligibility: those stay false, so only a
plan prepared with --evidence-policy preview-virtualized can accept it.

Each release artifact must be byte-identical to one the cohort ran
(artifacts.sha256): a summary can only pin bytes that were tested.

Usage:
  run-native-summary.py EVIDENCE_DIR --artifact vmmd=PATH ... > native-summary.json
"""
import argparse
import hashlib
import json
import re
import sys
from pathlib import Path

SCHEMA = "gregale.run-native-recovery-summary/v1"
FUNCTIONAL_SCHEMA = "gregale.run-native-recovery-functional/v1"
PROFILE = "native_process_recovery_owner_v3"
SOURCE = "github.com/onebox-faas/faas/pkg/e2etest/runlifecycle"
ARTIFACTS = ("vmmd", "kernel", "base", "guest_executor", "firecracker", "jailer", "jail_helper")
FIXTURES = {
    "TestSourceNativeRecoveryMetal": "native_recovery_customer_runs",
    "TestSourceTemplateClonesMetal": "template_cohort_customer_runs",
    "TestSourceWarmRestoreOOMMetal": "warm_oom_customer_runs",
}
SETTLEMENT = re.compile(
    r"settlement witness: customer_runs=(\d+) usage_entries_per_run=(\d+) "
    r"retained_payload_rows=(\d+) template_account_runs=(\d+) pre_teardown_leakcheck=pass\b")
WAKE = re.compile(r"wake witness: run=([0-9a-f-]{36}) method=\w+ jail_uid=\d+ kvm_only_device=true\b")
CRASH = re.compile(r"native recovery witness: phase=(\w+) .*post_capture_crash_leakcheck=pass\b")


class SummaryError(ValueError):
    pass


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def load_json(path):
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError) as err:
        raise SummaryError(f"{path.name}: {err}") from err


def events(path):
    out = []
    for line in path.read_text().splitlines():
        try:
            out.append(json.loads(line))
        except ValueError:
            continue
    return out


def verified_report(root):
    report = load_json(root / "report.json")
    if (report.get("schema") != FUNCTIONAL_SCHEMA or report.get("functional_pass") is not True
            or report.get("source_recovery_profile") != PROFILE):
        raise SummaryError("evidence is not a passing native-recovery cohort")
    # The verdict hashed the logs it judged; a summary must read the same bytes.
    for name in ("template-clones.jsonl", "process-exits.json"):
        if report.get("sha256", {}).get(name) != sha256(root / name):
            raise SummaryError(f"{name} differs from the verdict's copy")
    return report


def release_pins(root, artifacts):
    tested = set()
    for line in (root / "artifacts.sha256").read_text().splitlines():
        if line.strip():
            tested.add(line.split()[0])
    pins = {}
    for name in ARTIFACTS:
        path = artifacts.get(name)
        if not path:
            raise SummaryError(f"missing --artifact {name}=PATH")
        p = Path(path)
        if not p.is_absolute() or p.is_symlink() or not p.is_file():
            raise SummaryError(f"{name}: need an absolute path to a regular file, not a symlink")
        digest = sha256(p)
        if digest not in tested:
            raise SummaryError(f"{name}: {path} is not a file the cohort ran")
        pins[name] = digest
    return pins


def witnesses(root, log="template-clones.jsonl", fixtures=None):
    fixtures = FIXTURES if fixtures is None else fixtures
    passed, settlements, wakes, crashes = [], {}, set(), 0
    for event in events(root / log):
        test = event.get("Test") or ""
        if event.get("Package") != SOURCE or not test:
            continue
        if event.get("Action") == "pass":
            passed.append(test)
        if event.get("Action") != "output":
            continue
        text = event.get("Output", "")
        fixture = test.split("/")[0]
        if m := SETTLEMENT.search(text):
            if fixture not in fixtures or fixture in settlements:
                raise SummaryError(f"unexpected settlement witness in {test}")
            settlements[fixture] = tuple(int(v) for v in m.groups())
        if m := WAKE.search(text):
            wakes.add(m.group(1))
        if CRASH.search(text):
            crashes += 1
    missing = sorted(set(fixtures) - set(settlements))
    if missing:
        raise SummaryError("no settlement witness for " + ", ".join(missing))
    return sorted(set(passed)), settlements, wakes, crashes


def ledger(settlements):
    runs = {FIXTURES[name]: s[0] for name, s in settlements.items()}
    if len(runs) == 1:
        runs = {"customer_runs": next(iter(runs.values()))}
    per_run = {s[1] for s in settlements.values()}
    return dict(runs,
                total_customer_runs=sum(runs.values()),
                usage_entries_per_customer_run=per_run.pop() if len(per_run) == 1 else -1,
                retained_payload_rows=sum(s[2] for s in settlements.values()),
                template_account_runs=sum(s[3] for s in settlements.values()))


def fault_injection(root, report):
    """ADR-171 amendment 3: checkpoint scenarios ran on a test-tagged vmmd."""
    if report.get("sha256", {}).get("fault-injection.jsonl") != sha256(root / "fault-injection.jsonl"):
        raise SummaryError("fault-injection.jsonl differs from the verdict's copy")
    if report.get("sha256", {}).get("fault-injection-vmmd.sha256") != sha256(root / "fault-injection-vmmd.sha256"):
        raise SummaryError("fault-injection-vmmd.sha256 differs from the verdict's copy")
    line = (root / "fault-injection-vmmd.sha256").read_text().split()
    if not line or not re.fullmatch(r"[0-9a-f]{64}", line[0]):
        raise SummaryError("fault-injection vmmd hash missing")
    native = {"TestSourceNativeRecoveryMetal": FIXTURES["TestSourceNativeRecoveryMetal"]}
    passed, settlements, wakes, crashes = witnesses(root, "fault-injection.jsonl", native)
    return {
        "vmmd_sha256": line[0],
        "passed_tests": passed,
        "execution_ledger_assertions": ledger(settlements),
        "native_kvm_only_device_receipts": len(wakes),
        "post_capture_crash_leakchecks": crashes,
        "pre_teardown_leakchecks": len(settlements),
    }


def build(root, artifacts):
    root = Path(root)
    report = verified_report(root)
    pins = release_pins(root, artifacts)
    passed, settlements, wakes, crashes = witnesses(root)
    host = report["host"]
    split = report.get("release_binaries") is True
    if split and pins["vmmd"] == fault_injection(root, report)["vmmd_sha256"]:
        raise SummaryError("the release vmmd must not be the fault-injection build")
    summary = {
        "schema": SCHEMA,
        "functional_pass": True,
        "source_recovery_profile": PROFILE,
        "bare_metal_host": host.get("virtualization") == "none",
        "p0_3_complete": False,
        "runtime_release_eligibility": False,
        "evidence_policy_required": "preview-virtualized",
        "source": report["source"],
        "host": host,
        "release_artifact_sha256": pins,
        "checks": {"template-clones": {"passed_tests": passed}},
        "process_exits": load_json(root / "process-exits.json"),
        "execution_ledger_assertions": ledger(settlements),
        "native_kvm_only_device_receipts": len(wakes),
        "post_capture_crash_leakchecks": crashes,
        "pre_teardown_leakchecks": len(settlements),
        "functional_report_sha256": sha256(root / "report.json"),
        "limits": report.get("limits", []),
    }
    if split:
        summary["fault_injection"] = fault_injection(root, report)
    return summary


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("evidence", help="native-recovery cohort evidence directory")
    parser.add_argument("--artifact", action="append", default=[], metavar="NAME=PATH",
                        help="release artifact to pin: " + ", ".join(ARTIFACTS))
    args = parser.parse_args(argv)
    artifacts = {}
    for item in args.artifact:
        name, sep, path = item.partition("=")
        if not sep or name not in ARTIFACTS or name in artifacts:
            parser.error(f"bad --artifact {item!r}")
        artifacts[name] = path
    try:
        summary = build(args.evidence, artifacts)
    except (SummaryError, OSError) as err:
        print(f"run-native-summary: {err}", file=sys.stderr)
        return 1
    json.dump(summary, sys.stdout, indent=2, sort_keys=True)
    sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
