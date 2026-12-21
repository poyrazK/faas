import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path


ACTION = Path(__file__).resolve().parents[2] / ".github/actions/postgres-promotion-verify/verify.sh"
PROMOTION = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
RELEASE = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
OTHER_RELEASE = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
PROJECT = "shop"
ENVIRONMENT = "production"
SAVED_AT = "2026-12-05T12:00:00.1234Z"
EXPIRES_AT = "2027-01-04T12:00:00Z"
RETRY_AT = "2026-12-05T12:30:00Z"

FAKE_CLI = """#!/usr/bin/env python3
import json
import os
import sys
import time
from pathlib import Path

args = sys.argv[1:]
with open(os.environ["GREGALE_TEST_CALLS"], "a") as calls:
    calls.write(json.dumps(args) + "\\n")
data = json.loads(Path(os.environ["GREGALE_TEST_FIXTURE"]).read_text())
mode = "timeline" if "timeline" in args else "verify"
response = data[mode]
if response.get("delay"):
    time.sleep(response["delay"])
if response.get("stderr"):
    print(response["stderr"], file=sys.stderr)
print(json.dumps(response["body"]))
sys.exit(response["exit"])
"""


class PostgresPromotionVerifyActionTest(unittest.TestCase):
    def setUp(self):
        self.target = {
            "project": PROJECT,
            "environment": ENVIRONMENT,
            "promotion_id": PROMOTION,
            "target_release_id": RELEASE,
        }
        self.fixture = {
            "verify": {"body": {**self.target, "status": "regressed", "code": "query_regression_detected"}, "exit": 1},
            "timeline": {
                "body": {
                    **self.target,
                    "snapshot": {"status": "saved", "saved_at": SAVED_AT, "expires_at": EXPIRES_AT},
                    "sources": {"fixture": "unpublished-source-evidence"},
                },
                "exit": 0,
            },
        }

    def run_action(self, include_timeline=True, organization="acme"):
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            cli, fixture, calls, output, summary = (root / name for name in (
                "gregale", "fixture.json", "calls.jsonl", "output", "summary",
            ))
            cli.write_text(FAKE_CLI)
            cli.chmod(0o755)
            fixture.write_text(json.dumps(self.fixture))
            env = {
                **os.environ,
                "PATH": os.pathsep.join((str(root), os.environ["PATH"])),
                "GREGALE_TEST_CALLS": str(calls),
                "GREGALE_TEST_FIXTURE": str(fixture),
                "GITHUB_OUTPUT": str(output),
                "GITHUB_STEP_SUMMARY": str(summary),
                "GREG_PROJECT": PROJECT,
                "GREG_ENVIRONMENT": ENVIRONMENT,
                "GREG_ORGANIZATION": organization,
                "GREG_PROMOTION_ID": PROMOTION,
                "GREG_TARGET_RELEASE_ID": RELEASE,
                "GREG_TIMEOUT": "40m",
                "GREG_MIN_SLOWDOWN_PERCENT": "30",
                "GREG_MIN_ADDED_MS_PER_MINUTE": "1000",
                "GREG_EXPLAIN": "false",
            }
            env.pop("GREG_INCLUDE_TIMELINE", None)
            if include_timeline:
                env["GREG_INCLUDE_TIMELINE"] = "true"
            result = subprocess.run(["bash", ACTION], env=env, capture_output=True, text=True, timeout=22)
            self.assertTrue(output.is_file(), result.stderr)
            self.assertTrue(summary.is_file(), result.stderr)
            return (
                result,
                dict(line.split("=", 1) for line in output.read_text().splitlines()),
                summary.read_text(),
                [json.loads(line) for line in calls.read_text().splitlines()],
            )

    def test_regression_opens_exact_saved_timeline(self):
        result, outputs, summary, calls = self.run_action()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(outputs["status"], "regressed")
        self.assertEqual(outputs["code"], "query_regression_detected")
        self.assertEqual(outputs["timeline-status"], "saved")
        self.assertEqual(json.loads(outputs["timeline-follow-up"]), {
            "tool": "gregale_get_postgres_promotion_timeline",
            "arguments": {
                "project": PROJECT,
                "environment": ENVIRONMENT,
                "promotion_id": PROMOTION,
                "saved": True,
                "by_binding": True,
            },
        })
        self.assertEqual(len(calls), 2)
        self.assertEqual(calls[1], [
            "--json", "--http-retries=0", "--org", "acme", "postgres", "promotion-capture", "timeline",
            PROMOTION, "--project", PROJECT, "--scope", ENVIRONMENT, "--saved",
        ])
        self.assertIn(
            f"gregale --org acme postgres promotion-capture timeline {PROMOTION}"
            f" --project {PROJECT} --scope {ENVIRONMENT} --saved --by-binding",
            summary,
        )
        self.assertIn(f"Saved at `{SAVED_AT}`", summary)
        self.assertIn(f"Expires at `{EXPIRES_AT}`", summary)
        self.assertNotIn("unpublished-source-evidence", summary + result.stdout + result.stderr)

    def test_default_does_not_read_timeline(self):
        result, outputs, summary, calls = self.run_action(include_timeline=False)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(outputs, {"status": "regressed", "code": "query_regression_detected"})
        self.assertEqual(len(calls), 1)
        self.assertNotIn("timeline", summary)

    def test_verification_timeout_shows_pending_capture(self):
        self.fixture["verify"]["body"].update(status="timed_out", code="verification_wait_timed_out", retry_at=RETRY_AT)
        self.fixture["timeline"]["body"]["snapshot"] = {"status": "pending", "expires_at": EXPIRES_AT}
        result, outputs, summary, calls = self.run_action(organization="")
        self.assertEqual(result.returncode, 1)
        self.assertEqual(outputs["status"], "timed_out")
        self.assertEqual(outputs["timeline-status"], "pending")
        self.assertNotIn("timeline-follow-up", outputs)
        self.assertEqual(len(calls), 2)
        self.assertNotIn("--org", calls[1])
        self.assertIn(f"Check again after `{RETRY_AT}`", summary)
        self.assertNotIn("--by-binding", summary)

    def test_expired_capture_does_not_offer_saved_command(self):
        self.fixture["timeline"]["body"]["snapshot"] = {"status": "expired", "expires_at": EXPIRES_AT}
        result, outputs, summary, _ = self.run_action()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(outputs["timeline-status"], "expired")
        self.assertNotIn("timeline-follow-up", outputs)
        self.assertIn(f"Expires at `{EXPIRES_AT}`", summary)
        self.assertNotIn("--by-binding", summary)

    def test_mismatched_verification_does_not_read_timeline(self):
        self.fixture["verify"]["body"]["target_release_id"] = OTHER_RELEASE
        result, outputs, summary, calls = self.run_action()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(outputs, {"status": "error", "code": "verification_release_mismatch"})
        self.assertEqual(len(calls), 1)
        self.assertNotIn("--by-binding", summary)

    def test_mismatched_timeline_does_not_offer_saved_command(self):
        self.fixture["timeline"]["body"]["target_release_id"] = OTHER_RELEASE
        result, outputs, summary, calls = self.run_action()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(outputs["status"], "regressed")
        self.assertEqual(outputs["timeline-status"], "unavailable")
        self.assertNotIn("timeline-follow-up", outputs)
        self.assertEqual(len(calls), 2)
        self.assertNotIn("--by-binding", summary)

    def test_missing_verification_release_does_not_read_timeline(self):
        del self.fixture["verify"]["body"]["target_release_id"]
        for status, code in (("inconclusive", "release_graph_unavailable"), ("timed_out", "verification_wait_timeout")):
            with self.subTest(status=status):
                self.fixture["verify"]["body"].update(status=status, code=code)
                result, outputs, _, calls = self.run_action()
                self.assertEqual(result.returncode, 1)
                self.assertEqual(outputs, {"status": status, "code": code, "timeline-status": "unavailable"})
                self.assertEqual(len(calls), 1)

    def test_lookup_failure_preserves_passing_verdict(self):
        self.fixture["verify"]["body"].update(status="passed", code="query_budget_met")
        self.fixture["verify"]["exit"] = 0
        self.fixture["timeline"].update(exit=1, stderr="unpublished-cli-diagnostic")
        result, outputs, summary, calls = self.run_action()
        self.assertEqual(result.returncode, 0)
        self.assertEqual(outputs["status"], "passed")
        self.assertEqual(outputs["timeline-status"], "unavailable")
        self.assertNotIn("timeline-follow-up", outputs)
        self.assertEqual(len(calls), 2)
        self.assertNotIn("unpublished-cli-diagnostic", summary + result.stdout + result.stderr)

    def test_lookup_timeout_preserves_passing_verdict(self):
        self.fixture["verify"]["body"].update(status="passed", code="query_budget_met")
        self.fixture["verify"]["exit"] = 0
        self.fixture["timeline"]["delay"] = 30
        result, outputs, _, calls = self.run_action()
        self.assertEqual(result.returncode, 0)
        self.assertEqual(outputs["status"], "passed")
        self.assertEqual(outputs["timeline-status"], "unavailable")
        self.assertNotIn("timeline-follow-up", outputs)
        self.assertEqual(len(calls), 2)


if __name__ == "__main__":
    unittest.main()
