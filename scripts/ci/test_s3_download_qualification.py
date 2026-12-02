"""The release gate needs individual passes bound to the candidate backend."""

import argparse
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "ops"))
import s3_download_qualification as qualification


def event(package, name, action="pass"):
    return json.dumps({"Package": package, "Test": name, "Action": action}) + "\n"


class DownloadQualificationTest(unittest.TestCase):
    commit = "a" * 40

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.backend = {
            "id": "s3-fixture",
            "driver": "s3",
            "region": "bhs",
            "endpoint": "https://isolated.example.test",
            "s3_region": "bhs",
            "path_style": True,
            "namespace": "isolated-project",
        }
        self.config = self.directory / "config.json"
        self.evidence_dir = self.directory / "evidence"
        self.output = self.evidence_dir / "{backend_id}-{commit}-{provider_profile_sha256}.json".format(
            **qualification.evidence_identity(self.backend, self.commit)
        )
        self.record_args = argparse.Namespace(
            config=self.config, evidence_dir=self.evidence_dir, go="go", backend="s3-fixture", region="bhs"
        )
        self.check_args = argparse.Namespace(config=self.config, evidence_dir=self.evidence_dir, commit=self.commit)
        self.write_config(self.backend)

    def write_config(self, *backends):
        self.config.write_text(json.dumps({"backends": list(backends)}))

    def record(self, skipped=None, returncode=0):
        def run(argv, *, env, stdout, **kwargs):
            self.assertIn(f"^{qualification.LIVE_TEST}$", argv)
            self.assertEqual(env["FAAS_OBJECT_STORAGE_TEST_BACKEND"], self.backend["id"])
            self.assertEqual(env["FAAS_OBJECT_STORAGE_TEST_REGION"], self.backend["region"])
            self.assertEqual(Path(env["FAAS_OBJECT_STORAGE_CONFIG"]).read_bytes(), self.config.read_bytes())
            stdout.write(json.dumps({"Action": "output", "Output": "credential-fixture-never-publish"}) + "\n")
            for name in (*qualification.LIVE_CHECKS.values(), qualification.LIVE_TEST):
                stdout.write(event(qualification.LIVE_PACKAGE, name, "skip" if name == skipped else "pass"))
            return subprocess.CompletedProcess(argv, returncode)

        with (
            patch.dict(os.environ, {"FAAS_OBJECT_STORAGE_LIVE_TEST": "1"}),
            patch.object(qualification, "clean_revision", return_value=self.commit),
            patch.object(qualification.subprocess, "run", side_effect=run),
            contextlib.redirect_stdout(io.StringIO()),
        ):
            qualification.record(self.record_args)

    def test_ci_requires_the_postgresql_pass(self):
        required = [(package, name) for package, tests in qualification.CI_TESTS.items() for name in tests]
        passes = "".join(event(package, name) for package, name in required)
        qualification.require_passing_tests(io.StringIO(passes), required)
        missing_pg = "".join(
            event(package, name, "skip" if name == "TestObjectSignedURLE2EPG" else "pass")
            for package, name in required
        )
        with self.assertRaisesRegex(ValueError, "TestObjectSignedURLE2EPG"):
            qualification.require_passing_tests(io.StringIO(missing_pg), required)

    def test_records_scoped_evidence_without_raw_provider_output(self):
        self.record()
        raw = self.output.read_text()
        self.assertNotIn("credential-fixture-never-publish", raw)
        self.assertNotIn(self.backend["endpoint"], raw)
        self.assertEqual(self.output.stat().st_mode & 0o777, 0o600)
        self.write_config({**self.backend, "namespace": "candidate-project", "resumable_verified_downloads": True})
        with contextlib.redirect_stdout(io.StringIO()):
            qualification.check(self.check_args)
        with self.assertRaisesRegex(ValueError, "already recorded"):
            self.record()

    def test_does_not_publish_evidence_when_a_required_test_skips(self):
        with self.assertRaisesRegex(ValueError, "resume_range"):
            self.record(skipped=qualification.LIVE_CHECKS["resume_range"])
        self.assertFalse(self.output.exists())

    def test_does_not_publish_evidence_when_go_fails_after_pass_events(self):
        with self.assertRaisesRegex(ValueError, "qualification failed"):
            self.record(returncode=1)
        self.assertFalse(self.output.exists())

    def test_record_requires_explicit_live_opt_in(self):
        with patch.dict(os.environ, {"FAAS_OBJECT_STORAGE_LIVE_TEST": "0"}):
            with self.assertRaisesRegex(ValueError, "isolated provider configuration"):
                qualification.record(self.record_args)
        self.assertFalse(self.output.exists())

    def test_preflight_checks_all_resume_enabled_backends_and_requires_the_exact_commit(self):
        self.record()
        candidate = {**self.backend, "resumable_verified_downloads": True}
        self.write_config(candidate, {**candidate, "id": "other-backend"})
        with self.assertRaisesRegex(ValueError, "other-backend needs qualification"):
            qualification.check(self.check_args)
        self.write_config(candidate)
        self.check_args.commit = "b" * 40
        with self.assertRaisesRegex(ValueError, "needs qualification"):
            qualification.check(self.check_args)

    def test_preflight_rejects_changed_profile_region_or_incomplete_evidence(self):
        self.record()
        candidate = {**self.backend, "resumable_verified_downloads": True}
        self.write_config({**candidate, "path_style": False})
        with self.assertRaisesRegex(ValueError, "needs qualification"):
            qualification.check(self.check_args)
        self.write_config({**candidate, "region": "another-region"})
        with self.assertRaisesRegex(ValueError, "does not match"):
            qualification.check(self.check_args)
        self.write_config(candidate)
        report = json.loads(self.output.read_text())
        report["checks"]["resume_range"] = "skip"
        self.output.write_text(json.dumps(report))
        with self.assertRaisesRegex(ValueError, "does not match"):
            qualification.check(self.check_args)

    def test_disabled_backend_does_not_require_evidence(self):
        with contextlib.redirect_stdout(io.StringIO()):
            qualification.check(self.check_args)
        self.assertFalse(self.evidence_dir.exists())

    def test_existing_release_preflight_fails_before_api_calls_without_evidence(self):
        self.write_config({**self.backend, "resumable_verified_downloads": True})
        result = subprocess.run(
            ["bash", str(ROOT / "deploy" / "scripts" / "object-storage-release-preflight.sh")],
            env={
                **os.environ,
                "FAAS_TOKEN": "",
                "GREGALE_S3_RELEASE_CONFIG": str(self.config),
                "GREGALE_S3_DOWNLOAD_EVIDENCE_DIR": str(self.evidence_dir),
                "GREGALE_S3_RELEASE_COMMIT": self.commit,
            },
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("needs qualification evidence", result.stderr)


if __name__ == "__main__":
    unittest.main()
