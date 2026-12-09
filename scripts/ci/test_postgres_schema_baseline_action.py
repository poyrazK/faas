import hashlib
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
ACTIONS = ROOT / ".github/actions"
ACTION = "postgres-schema-baseline-check"
DATABASE = "11111111-1111-4111-8111-111111111111"
PROJECT = "22222222-2222-4222-8222-222222222222"
ENVIRONMENT = "33333333-3333-4333-8333-333333333333"
PRIVATE = "private_catalog_marker"

FAKE_CLI = r'''#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

assert sys.argv[1:5] == ["--non-interactive", "postgres", "schema", "review"]
assert "FAAS_TOKEN" not in os.environ
assert "ACTIONS_ID_TOKEN_REQUEST_TOKEN" not in os.environ
args = sys.argv[5:]
is_handoff = args[0] == "--handoff"
candidate = Path(args[1]) / "candidate" if is_handoff else Path(args[0])
fixture = json.loads((candidate / "fixture.json").read_text())
base = Path(args[args.index("--manifest") + 1]).read_text()
head = Path(args[args.index("--proposed-manifest") + 1]).read_text()
assert base == fixture["base_blob"] and head == fixture["head_blob"]
if is_handoff:
    assert args[args.index("--expected-handoff-sha256") + 1] == fixture["handoff_sha"]
else:
    assert args[args.index("--expected-candidate-sha256") + 1] == fixture["candidate_sha"]
    assert any(Path(arg).name == fixture["database"] + ".json" for arg in args)
assert args[-1] == "--json"
print(fixture["private"], file=sys.stderr)
print(json.dumps(fixture["body"]))
sys.exit(fixture["exit"])
'''

RELEASE_CLI = r'''#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

here = Path(__file__).parent
args = sys.argv[1:]
if args[:4] == ["--non-interactive", "postgres", "schema", "verify"]:
    assert "FAAS_TOKEN" not in os.environ and "ACTIONS_ID_TOKEN_REQUEST_TOKEN" not in os.environ
    real = here / "real-gregale"
    if real.exists():
        os.execv(real, [str(real), *args])
    fixture = json.loads((here / "release-fixture.json").read_text())
    for flag, key in (("--release-commit", "release_commit"), ("--review-report", "report_path"), ("--manifest", "git_path")):
        assert args[args.index(flag) + 1] == fixture[key]
    if fixture["exit"] == 0:
        Path(args[args.index("--out") + 1]).write_text(fixture["release_blob"])
    print(json.dumps(fixture["body"]))
    sys.exit(fixture["exit"])

assert args[:3] == ["projects", "environments", "preflight"]
manifest = Path(args[args.index("--postgres-schema-baselines") + 1])
Path(os.environ["ACTION_TEST_RELEASE_MANIFEST"]).write_bytes(manifest.read_bytes())
live = here / "fake-preflight"
os.execv(live, [str(live), *args])
'''


def fingerprint(value):
    return hashlib.sha256(json.dumps(value, separators=(",", ":")).encode()).hexdigest()


class PostgresSchemaBaselineActionTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="gregale-schema-baseline-action-")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.repo = self.root / "consumer"
        self.initialize_repo("sha1")

        self.manifest = self.repo / "evidence/baseline file.json"
        self.manifest.parent.mkdir()
        self.before_objects = [{"kind": "relation", "relation": PRIVATE, "definition": "r"}]
        self.after_objects = [
            {"kind": "column", "relation": PRIVATE, "name": "id", "definition": "bigint"},
            *self.before_objects,
        ]
        self.approved = self.make_manifest(self.before_objects)
        self.candidate = self.make_manifest(self.after_objects)
        self.pin = fingerprint(self.candidate)
        self.base = self.commit_manifest(self.approved)
        self.head = self.commit_manifest(self.candidate)
        self.manifest.write_text("worktree contents must never be read")

        self.approved_dir = self.root / "approved snapshots"
        self.approved_dir.mkdir()
        self.write_json(self.approved_dir / (DATABASE + ".json"), self.snapshot(self.before_objects))
        self.candidate_dir = self.root / "private candidate"
        (self.candidate_dir / "snapshots").mkdir(parents=True)
        self.write_json(self.candidate_dir / "postgres-schema.json", self.candidate)
        self.candidate_snapshot = self.candidate_dir / "snapshots" / (DATABASE + ".json")
        self.write_json(self.candidate_snapshot, self.snapshot(self.after_objects))
        self.write_json(self.candidate_dir / "review.json", {
            "schema_version": 1, "status": "drift", "project_id": PROJECT, "environment_id": ENVIRONMENT,
            "manifest_sha256": fingerprint(self.approved),
            "candidate": {"status": "review_required", "approved_manifest_sha256": fingerprint(self.approved),
                          "candidate_manifest_sha256": self.pin, "affected_database_ids": [DATABASE]},
            "databases": [{"database_id": DATABASE, "status": "drift",
                           "changes": [{"kind": "column", "relation": PRIVATE, "name": "id", "action": "added"}]}],
        })

        release = self.root / "release/.github/actions"
        shutil.copytree(ACTIONS / ACTION, release / ACTION)
        self.entrypoint = release / ACTION / "src/run.sh"
        deploy = release / "deploy"
        (deploy / "src").mkdir(parents=True)
        (deploy / "bin").mkdir()
        shutil.copyfile(ACTIONS / "deploy/src/cli.sh", deploy / "src/cli.sh")
        self.cli = deploy / "bin/gregale"
        self.actual_cli = os.environ.get("GREGALE_SCHEMA_TEST_CLI")

    def git(self, *args):
        return subprocess.check_output(["git", "-C", self.repo, *args], text=True).strip()

    def initialize_repo(self, object_format):
        self.repo.mkdir()
        self.git("init", "--quiet", "--object-format=" + object_format)
        self.git("config", "user.email", "fixture@example.test")
        self.git("config", "user.name", "Fixture")
        self.git("config", "commit.gpgsign", "false")
        self.git("config", "core.hooksPath", "/dev/null")

    @staticmethod
    def write_json(path, value):
        path.write_text(json.dumps(value, indent=2) + "\n")

    @staticmethod
    def make_manifest(objects):
        return {"schema_version": 1, "project_id": PROJECT, "environment_id": ENVIRONMENT,
                "databases": [{"database_id": DATABASE, "sha256": fingerprint(objects)}]}

    @staticmethod
    def snapshot(objects):
        return {"schema_version": 1, "captured_at": "2026-12-07T00:00:00Z", "objects": objects,
                "target": {"database_id": DATABASE, "project_id": PROJECT, "environment_id": ENVIRONMENT,
                           "app_id": "app-checkout", "scope": "production", "schema": "public"}}

    def commit(self):
        self.git("add", "--all")
        self.git("commit", "--quiet", "-m", "fixture")
        return self.git("rev-parse", "HEAD")

    def commit_manifest(self, value):
        self.write_json(self.manifest, value)
        return self.commit()

    def stage_handoff(self):
        handoff = self.root / "received-review"
        shutil.copytree(self.approved_dir, handoff / "approved-snapshots")
        shutil.copytree(self.candidate_dir, handoff / "candidate")
        evidence = {str(path.relative_to(handoff)): hashlib.sha256(path.read_bytes()).hexdigest()
                    for path in handoff.rglob("*.json")}
        receipt = handoff / "handoff.json"
        self.write_json(receipt, {"schema_version": 1, "project_id": PROJECT, "environment_id": ENVIRONMENT,
                                 "approved_manifest_sha256": fingerprint(self.approved),
                                 "candidate_manifest_sha256": self.pin, "files": evidence})
        return handoff, {"INPUT_APPROVED_SNAPSHOTS_DIR": "", "INPUT_CANDIDATE_DIR": "",
                         "INPUT_EXPECTED_CANDIDATE_SHA256": "", "INPUT_HANDOFF_DIR": str(handoff),
                         "INPUT_EXPECTED_HANDOFF_SHA256": hashlib.sha256(receipt.read_bytes()).hexdigest()}

    def run_check(self, status, code, *, fake_only=False, **inputs):
        output, summary = (self.root / name for name in ("output", "summary"))
        for path in (output, summary):
            path.write_text("")
        if self.actual_cli and not fake_only:
            self.cli.symlink_to(Path(self.actual_cli).resolve())
        else:
            body = {"schema_version": 1, "status": "proposal_verified" if status == "verified" else "blocked",
                    "code": code, "detail": PRIVATE, "approved_manifest_sha256": fingerprint(self.approved),
                    "candidate_manifest_sha256": self.pin, "proposed_manifest_sha256": self.pin,
                    "affected_database_ids": [DATABASE], "databases": [{"name": PRIVATE}]}
            if code == "review_unavailable":
                body["affected_database_ids"] = [False]
                body.update(status="proposal_verified", code="schema_proposal_verified")
            handoff = inputs.get("INPUT_HANDOFF_DIR")
            fixture_dir = Path(handoff) / "candidate" if handoff else self.candidate_dir
            if handoff:
                body["handoff"] = {"sha256": inputs.get("INPUT_EXPECTED_HANDOFF_SHA256", "")}
            self.write_json(fixture_dir / "fixture.json", {
                "base_blob": json.dumps(self.approved, indent=2) + "\n",
                "head_blob": json.dumps(self.candidate, indent=2) + "\n",
                "candidate_sha": self.pin, "database": DATABASE, "private": PRIVATE, "body": body,
                "handoff_sha": inputs.get("INPUT_EXPECTED_HANDOFF_SHA256", ""),
                "exit": 0 if status == "verified" or code == "review_unavailable" else 2,
            })
            self.cli.write_text(FAKE_CLI)
            self.cli.chmod(0o755)
        env = {**os.environ, "GITHUB_WORKSPACE": str(self.repo), "RUNNER_TEMP": str(self.root),
               "GITHUB_OUTPUT": str(output), "GITHUB_STEP_SUMMARY": str(summary),
               "INPUT_BASE_SHA": self.base, "INPUT_HEAD_SHA": self.head,
               "INPUT_MANIFEST": str(self.manifest.relative_to(self.repo)),
               "INPUT_APPROVED_SNAPSHOTS_DIR": str(self.approved_dir), "INPUT_CANDIDATE_DIR": str(self.candidate_dir),
               "INPUT_HANDOFF_DIR": "", "INPUT_EXPECTED_HANDOFF_SHA256": "",
               "INPUT_EXPECTED_CANDIDATE_SHA256": self.pin, "FAAS_TOKEN": PRIVATE,
               "ACTIONS_ID_TOKEN_REQUEST_TOKEN": PRIVATE, **inputs}
        env.pop("ACTION_PATH", None)
        result = subprocess.run(["bash", self.entrypoint], env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, int(status != "verified"), result.stderr)
        outputs = dict(line.split("=", 1) for line in output.read_text().splitlines())
        self.assertEqual((outputs["status"], outputs["code"]), (status, code), result.stderr)
        report = Path(outputs["report-file"])
        self.assertFalse((report.parent / "work").exists(), "private working files were retained")
        for text in (output.read_text(), summary.read_text(), report.read_text(), result.stdout, result.stderr):
            self.assertNotIn(PRIVATE, text)
        if status != "verified":
            self.assertEqual(outputs["manifest-path"], "")
            self.assertEqual(outputs["affected-database-ids"], "[]")
        return outputs, json.loads(report.read_text()), summary.read_text()

    def test_verifies_committed_blobs_and_passes_head_manifest_to_preflight(self):
        outputs, report, summary = self.run_check("verified", "schema_proposal_verified")
        self.assertEqual(json.loads(Path(outputs["manifest-path"]).read_text()), self.candidate)
        self.assertEqual(outputs["candidate-sha256"], self.pin)
        self.assertEqual(json.loads(outputs["affected-database-ids"]), [DATABASE])
        self.assertEqual((report["base_sha"], report["head_sha"]), (self.base, self.head))
        self.assertEqual(report["approved_manifest_sha256"], fingerprint(self.approved))
        self.assertIn(DATABASE, summary)

    def test_reports_stale_base(self):
        revised = self.make_manifest([])
        self.base = self.commit_manifest(revised)
        self.approved = revised
        self.run_check("blocked", "approved_baseline_changed")

    def test_accepts_private_handoff_and_reports_its_checksum(self):
        _, inputs = self.stage_handoff()
        outputs, report, _ = self.run_check("verified", "schema_proposal_verified", **inputs)
        self.assertEqual(outputs["handoff-sha256"], inputs["INPUT_EXPECTED_HANDOFF_SHA256"])
        self.assertEqual(report["handoff_sha256"], outputs["handoff-sha256"])
        self.assertEqual(outputs["candidate-sha256"], self.pin)

    def test_rejects_changed_handoff_file_bytes(self):
        handoff, inputs = self.stage_handoff()
        snapshot = handoff / "approved-snapshots" / (DATABASE + ".json")
        snapshot.write_bytes(snapshot.read_bytes() + b"\n")
        self.run_check("blocked", "handoff_file_mismatch", **inputs)

    def test_rejects_changed_handoff_receipt_bytes(self):
        handoff, inputs = self.stage_handoff()
        receipt = handoff / "handoff.json"
        receipt.write_bytes(receipt.read_bytes() + b"\n")
        self.run_check("blocked", "handoff_fingerprint_mismatch", **inputs)

    def test_reports_missing_handoff_evidence(self):
        handoff, inputs = self.stage_handoff()
        (handoff / "candidate/review.json").unlink()
        self.run_check("failed", "handoff_unavailable", **inputs)

    def test_rejects_handoff_when_the_approved_base_changes(self):
        _, inputs = self.stage_handoff()
        revised = self.make_manifest([])
        self.base = self.commit_manifest(revised)
        self.approved = revised
        self.run_check("blocked", "approved_baseline_changed", **inputs)

    def test_rejects_mixed_evidence_inputs(self):
        _, inputs = self.stage_handoff()
        inputs["INPUT_EXPECTED_CANDIDATE_SHA256"] = self.pin
        self.run_check("failed", "invalid_evidence_inputs", **inputs)

    def test_rejects_a_different_manifest_at_head(self):
        revised = self.make_manifest([])
        self.head = self.commit_manifest(revised)
        self.candidate = revised
        self.run_check("blocked", "proposed_manifest_mismatch")

    def test_rejects_tampered_private_evidence(self):
        self.write_json(self.candidate_snapshot, self.snapshot(self.before_objects))
        self.run_check("blocked", "candidate_snapshot_mismatch")

    def test_distinguishes_missing_evidence_from_a_review_block(self):
        self.run_check("failed", "evidence_unavailable", INPUT_CANDIDATE_DIR=str(self.root / "missing"))

    def test_rejects_a_manifest_symlink_committed_at_head(self):
        self.manifest.unlink()
        self.manifest.symlink_to("elsewhere.json")
        self.head = self.commit()
        self.run_check("blocked", "head_manifest_unavailable")

    def test_requires_full_commit_shas(self):
        self.run_check("failed", "invalid_commit_sha", INPUT_HEAD_SHA="HEAD")

    def test_reports_unavailable_commit(self):
        self.run_check("failed", "commits_unavailable", INPUT_HEAD_SHA="1" * 40)

    def test_rejects_a_sha1_length_abbreviation_in_a_sha256_repository(self):
        self.repo = self.root / "consumer-sha256"
        self.initialize_repo("sha256")
        self.manifest = self.repo / "postgres-schema.json"
        self.base = self.commit_manifest(self.approved)
        self.head = self.commit_manifest(self.candidate)
        self.run_check("failed", "commits_unavailable", INPUT_HEAD_SHA=self.head[:40])

    def test_rejects_malformed_verification_output(self):
        self.run_check("failed", "review_unavailable", fake_only=True)

    def run_release_preflight(self, *, release_changed=False, report_missing=False, live_mode="match"):
        pr_outputs, report, _ = self.run_check("verified", "schema_proposal_verified")
        Path(pr_outputs["manifest-path"]).unlink()

        pr_checkout = self.repo
        git_path = self.manifest.relative_to(pr_checkout)
        self.repo = self.root / "release-checkout"
        subprocess.run(["git", "clone", "--quiet", "--no-checkout", pr_checkout, self.repo], check=True)
        self.git("config", "user.email", "release@example.test")
        self.git("config", "user.name", "Release fixture")
        self.git("config", "commit.gpgsign", "false")
        self.git("config", "core.hooksPath", "/dev/null")
        self.git("checkout", "--quiet", "--detach", self.base)
        release_value = self.make_manifest([]) if release_changed else self.candidate
        release_blob = json.dumps(release_value, separators=(",", ":")) + "\n"
        release_file = self.repo / git_path
        release_file.write_text(release_blob)
        release_commit = self.commit()
        self.assertNotEqual(release_commit, self.head)
        release_file.write_text("dirty release checkout must never be read")

        job = self.root / "release-job"
        job.mkdir()
        report_path = job / "trusted-review.json"
        if not report_missing:
            self.write_json(report_path, report)
        actions = self.entrypoint.parents[2]
        shutil.copytree(ACTIONS / "environment-preflight", actions / "environment-preflight")
        shutil.copyfile(ACTIONS / "deploy/src/version.txt", actions / "deploy/src/version.txt")
        self.cli.unlink()
        self.cli.write_text(RELEASE_CLI)
        self.cli.chmod(0o700)
        if self.actual_cli:
            (self.cli.parent / "real-gregale").symlink_to(Path(self.actual_cli).resolve())

        fixtures = ROOT / "scripts/ci/fixtures"
        live = self.cli.parent / "fake-preflight"
        shutil.copyfile(fixtures / "environment_preflight_fake_gregale.sh", live)
        live.chmod(0o700)
        fake_curl = job / "curl"
        shutil.copyfile(fixtures / "environment_preflight_fake_curl.sh", fake_curl)
        fake_curl.chmod(0o700)

        reviewed = self.pin
        release_sha = fingerprint(release_value)
        code_prefix = "postgres_schema_"
        review_status, review_code, verify_exit = "verified", code_prefix + "release_manifest_verified", 0
        if report_missing:
            review_status, review_code, verify_exit = "failed", code_prefix + "review_report_unavailable", 1
        elif release_changed:
            review_status, review_code, verify_exit = "blocked", code_prefix + "release_manifest_mismatch", 2
        self.write_json(self.cli.parent / "release-fixture.json", {
            "release_commit": release_commit, "report_path": str(report_path), "git_path": str(git_path),
            "release_blob": release_blob, "exit": verify_exit,
            "body": {"schema_version": 1, "status": review_status, "code": review_code, "release_commit": release_commit,
                     "reviewed_manifest_sha256": "" if report_missing else reviewed,
                     "release_manifest_sha256": "" if report_missing else release_sha},
        })
        output, summary = job / "output", job / "summary"
        env = {**os.environ, "GITHUB_WORKSPACE": str(self.repo), "PATH": str(job) + os.pathsep + os.environ["PATH"],
               "GITHUB_OUTPUT": str(output), "GITHUB_STEP_SUMMARY": str(summary),
               "INPUT_PROJECT": "shop", "INPUT_FROM": "staging", "INPUT_TO": "production",
               "INPUT_PROFILE": str(ACTIONS / "environment-preflight/README.md"), "INPUT_API_KEY": "",
               "INPUT_OIDC_AUDIENCE": "gregale", "INPUT_API_BASE": "https://api.example.test",
               "INPUT_POSTGRES_SCHEMA_BASELINES": str(git_path), "INPUT_POSTGRES_WRITER_EVIDENCE": "",
               "INPUT_POSTGRES_SCHEMA_REVIEW_REPORT": str(report_path), "INPUT_POSTGRES_SCHEMA_RELEASE_COMMIT": release_commit,
               "ACTIONS_ID_TOKEN_REQUEST_URL": "https://actions.example.test/token?api-version=2.0",
               "ACTIONS_ID_TOKEN_REQUEST_TOKEN": PRIVATE, "FAAS_TOKEN": PRIVATE,
               "ACTION_TEST_CURL_SEEN": str(job / "curl-seen"), "ACTION_TEST_EXCHANGE_REQUEST": str(job / "exchange"),
               "ACTION_TEST_ARGS": str(job / "args"), "ACTION_TEST_TOKEN": str(job / "token"), "ACTION_TEST_API": str(job / "api"),
               "ACTION_TEST_SCHEMA_MODE": "drift" if live_mode == "drift" else "match", "ACTION_TEST_STATUS": "ready",
               "ACTION_TEST_SCHEMA_FINGERPRINT": fingerprint(self.approved) if live_mode == "other_manifest" else reviewed,
               "ACTION_TEST_RELEASE_MANIFEST": str(job / "verified-manifest"), "ACTION_TEST_WRITER_STATUS": "",
               "ACTION_TEST_BAD_SCOPES": "false"}
        env.pop("ACTION_PATH", None)
        result = subprocess.run(["bash", actions / "environment-preflight/src/run.sh"], env=env,
                                capture_output=True, text=True, timeout=60)
        expected = "failed" if report_missing else "blocked" if release_changed or live_mode != "match" else "ready"
        self.assertEqual(result.returncode, int(expected != "ready"), result.stderr)
        outputs = dict(line.split("=", 1) for line in output.read_text().splitlines())
        self.assertEqual(outputs["status"], expected)
        self.assertEqual(outputs["postgres-schema-review-status"], review_status)
        self.assertEqual(outputs["postgres-schema-review-code"], review_code)
        if verify_exit == 0:
            self.assertTrue((job / "curl-seen").exists())
            self.assertEqual((job / "verified-manifest").read_text(), release_blob)
            self.assertEqual(outputs["postgres-schema-release-sha256"], release_sha)
        else:
            self.assertFalse((job / "curl-seen").exists())
            self.assertFalse((job / "verified-manifest").exists())
            self.assertEqual(outputs["postgres-schema-status"], "not_requested")
        for text in (result.stdout, result.stderr, output.read_text(), summary.read_text()):
            self.assertNotIn(PRIVATE, text)
        return outputs, summary.read_text()

    def test_release_job_accepts_same_digest_at_a_new_commit(self):
        outputs, summary = self.run_release_preflight()
        self.assertEqual(outputs["postgres-schema-status"], "match")
        self.assertEqual(outputs["postgres-schema-reviewed-sha256"], self.pin)
        self.assertIn(self.pin, summary)

    def test_release_job_stops_before_auth_when_manifest_changes(self):
        outputs, summary = self.run_release_preflight(release_changed=True)
        self.assertEqual(outputs["postgres-schema-reviewed-sha256"], self.pin)
        self.assertNotEqual(outputs["postgres-schema-release-sha256"], self.pin)
        self.assertIn(outputs["postgres-schema-release-sha256"], summary)

    def test_release_job_distinguishes_missing_report(self):
        self.run_release_preflight(report_missing=True)

    def test_release_job_keeps_live_drift_as_a_separate_verdict(self):
        outputs, _ = self.run_release_preflight(live_mode="drift")
        self.assertEqual(outputs["postgres-schema-status"], "drift")
        self.assertEqual(outputs["postgres-schema-code"], "postgres_schema_drift")

    def test_release_job_rejects_live_verdict_for_a_different_fingerprint(self):
        outputs, _ = self.run_release_preflight(live_mode="other_manifest")
        self.assertEqual(outputs["postgres-schema-status"], "unknown")
        self.assertEqual(outputs["postgres-schema-code"], "postgres_schema_manifest_mismatch")


if __name__ == "__main__":
    unittest.main()
