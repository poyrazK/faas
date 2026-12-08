"""Exercise the production Action against isolated GitHub and Gregale APIs."""

import json
import os
import subprocess
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


ACTION = Path(__file__).resolve().parents[2] / ".github/actions/stage-production/src/stage.sh"
HEAD = "a" * 40
APP = "11111111-1111-4111-8111-111111111111"
OLD = "22222222-2222-4222-8222-222222222222"
CANDIDATE = "33333333-3333-4333-8333-333333333333"
TOKEN = "fp_oidc_" + "f" * 48
REVIEW = {
    "app_id": APP, "repo": "octo/shop", "commit_sha": HEAD, "installation_id": 7,
    "repository_id": 8, "source_root": "",
    "release_review": {"app_id": APP, "scope": "default", "serving_deployment_ids": [OLD]},
}


class StagedProductionActionTest(unittest.TestCase):
    def setUp(self):
        self.http_status = 200
        self.receipt_deployment = CANDIDATE
        self.required_github_check = ""
        self.publish_verification_status = False
        self.serving = OLD
        self.github_head = HEAD
        self.staged = None
        self.check = None
        self.configuration_check = None
        self.configuration_checks = []
        self.admission_checks = None
        self.submissions = 0
        self.probed = []
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.output = Path(work.name) / "output"
        self.summary = Path(work.name) / "summary"
        self.output.touch()
        fixture = self

        class APIs(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def send_json(self, body, status=200):
                self.send_response(status)
                self.end_headers()
                self.wfile.write(json.dumps(body).encode())

            def configuration(self, checks):
                status = "ready"
                if any(check["status"] == "unknown" for check in checks):
                    status = "unknown"
                if any(check["status"] in ("missing", "not_ready") for check in checks):
                    status = "blocked"
                return {"app_id": APP, "app": "shop", "scope": "default", "commit_sha": HEAD,
                        "status": status, "checks": checks}

            def do_GET(self):
                if self.path == "/repos/octo/shop/branches/main":
                    return self.send_json({"commit": {"sha": fixture.github_head}})
                if self.path == "/oidc?audience=gregale":
                    return self.send_json({"value": "signed-github-assertion"})
                if self.path != f"/v1/deployments/{CANDIDATE}" or not fixture.staged:
                    return self.send_json({}, 404)
                if self.headers["Authorization"] != "Bearer " + TOKEN:
                    return self.send_json({}, 403)
                observed = fixture.application_response()
                return self.send_json({
                    **fixture.staged, "status": "live" if observed == 200 else "failed",
                    "hosting_receipt": {
                        "deployment_id": CANDIDATE, "app_id": APP,
                        "smoke": {
                            "deployment_id": fixture.receipt_deployment, "path": "/healthz",
                            "verification": "http_health", "authentication": "platform_challenge",
                            "status_code": observed, "status": "verified" if observed == 200 else "failed",
                        },
                    },
                })

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                if self.path == "/v1/auth/oidc/exchange":
                    if body != {"provider": "github", "app": "shop", "aud": "gregale",
                                "token": "signed-github-assertion"}:
                        return self.send_json({}, 403)
                    return self.send_json({"bearer": TOKEN})
                if self.path == "/repos/octo/shop/check-runs":
                    if body["status"] == "completed":
                        fixture.configuration_check = body
                    return self.send_json({"id": 81}, 201)
                if self.headers["Authorization"] != "Bearer " + TOKEN:
                    return self.send_json({}, 403)
                if self.path == "/v1/apps/shop/source-review" and body == {
                    "repo": "octo/shop", "ref": HEAD, "check_configuration": True,
                }:
                    return self.send_json({**REVIEW, "configuration_preflight":
                                           self.configuration(fixture.configuration_checks)})
                expected = {
                    "repo": "octo/shop", "ref": HEAD, "source_branch": "main",
                    "stage_verification_path": "/healthz", "expected_source": REVIEW,
                    "no_triggers": True, "traffic_percent": 0,
                }
                if fixture.required_github_check:
                    expected["stage_github_check"] = fixture.required_github_check
                if fixture.publish_verification_status:
                    expected["stage_verification_workflow"] = True
                if self.path != "/v1/apps/shop/deployments/source-ref" or body != expected:
                    return self.send_json({}, 409)
                fixture.submissions += 1
                if fixture.admission_checks:
                    return self.send_json({"configuration_preflight":
                                           self.configuration(fixture.admission_checks)}, 409)
                fixture.staged = {
                    "id": CANDIDATE, "app_id": APP, "commit_sha": HEAD, "status": "queued",
                    "traffic_percent": 0, "scope": "default", "stage_state": {
                        "staged_response_path": "/healthz",
                        "staged_predecessor_deployment_id": OLD,
                    },
                }
                return self.send_json(fixture.staged, 202)

            def do_PATCH(self):
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                if self.path == "/repos/octo/shop/check-runs/81":
                    fixture.check = body
                    return self.send_json({})
                # The Action credential may stage a release but cannot publish it.
                if self.path != f"/v1/deployments/{CANDIDATE}/traffic" or (
                    self.headers["Authorization"] != "Bearer reviewer" or body != {
                        "traffic_percent": 100, "expected_serving_deployment_id": OLD,
                    } or fixture.http_status != 200 or fixture.receipt_deployment != CANDIDATE
                ):
                    return self.send_json({}, 409)
                fixture.serving = CANDIDATE
                return self.send_json({"id": CANDIDATE, "traffic_percent": 100})

        server = ThreadingHTTPServer(("127.0.0.1", 0), APIs)
        self.addCleanup(server.server_close)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join)
        self.addCleanup(server.shutdown)
        self.origin = f"http://127.0.0.1:{server.server_port}"

    def application_response(self):
        self.probed.append(CANDIDATE)
        if origin := os.environ.get("GREGALE_TEST_STAGED_FASTAPI_URL"):
            request = urllib.request.Request(
                f"{origin}/{CANDIDATE}/healthz?status={self.http_status}",
                headers={"Authorization": "Bearer private-fixture"},
            )
            try:
                response = urllib.request.urlopen(request, timeout=5)
            except urllib.error.HTTPError as error:
                response = error
            with response:
                self.assertEqual(json.load(response), {"deployment_id": CANDIDATE})
                return response.status
        return self.http_status

    def run_action(self):
        env = dict(os.environ, FAAS_API=self.origin, INPUT_APP="shop", INPUT_REPO="octo/shop",
                   INPUT_REF=HEAD, INPUT_ENVIRONMENT="", INPUT_WAIT="true", INPUT_WAIT_TIMEOUT="5",
                   INPUT_STAGE_VERIFICATION_PATH="/healthz", INPUT_STAGE_GITHUB_CHECK=self.required_github_check,
                   INPUT_STAGE_VERIFICATION_WORKFLOW=str(self.publish_verification_status).lower(),
                   GITHUB_EVENT_NAME="push",
                   GITHUB_SHA=HEAD, GITHUB_REPOSITORY="octo/shop", GITHUB_REF="refs/heads/main",
                   GITHUB_API_URL=self.origin, GITHUB_TOKEN="checks-token", GITHUB_OUTPUT=str(self.output),
                   GITHUB_STEP_SUMMARY=str(self.summary), ACTIONS_ID_TOKEN_REQUEST_URL=self.origin + "/oidc",
                   ACTIONS_ID_TOKEN_REQUEST_TOKEN="oidc-request", GREGALE_STAGE_POLL_SECONDS="0")
        return subprocess.run(["bash", str(ACTION)], env=env, capture_output=True, text=True, timeout=15)

    def promote(self):
        request = urllib.request.Request(
            self.origin + f"/v1/deployments/{CANDIDATE}/traffic", method="PATCH",
            headers={"Content-Type": "application/json", "Authorization": "Bearer reviewer"},
            data=json.dumps({"traffic_percent": 100, "expected_serving_deployment_id": OLD}).encode(),
        )
        return urllib.request.urlopen(request, timeout=5)

    def test_pass_stays_at_zero_until_reviewed_promotion(self):
        result = self.run_action()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("status=verified", self.output.read_text())
        self.assertIn("http-status=200", self.output.read_text())
        self.assertIn(f"--deployment {CANDIDATE} --if-serving {OLD}", self.summary.read_text())
        self.assertEqual(self.check["conclusion"], "success")
        release_url = f"{self.origin}/dashboard/releases/{CANDIDATE}"
        self.assertEqual(self.check["details_url"], release_url)
        self.assertIn(f"release-url={release_url}", self.output.read_text())
        self.assertIn(f"[`{CANDIDATE}`]({release_url})", self.summary.read_text())
        self.assertEqual(self.probed, [CANDIDATE])
        self.assertEqual(self.serving, OLD)
        with self.promote() as response:
            self.assertEqual(json.load(response), {"id": CANDIDATE, "traffic_percent": 100})
        self.assertEqual(self.serving, CANDIDATE)

    def test_reports_verified_if_traffic_moves_before_polling(self):
        probe = self.application_response
        def promoted_before_poll():
            self.staged["traffic_percent"] = 1
            return probe()
        self.application_response = promoted_before_poll

        result = self.run_action()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("status=verified", self.output.read_text())
        self.assertIn("http-status=200", self.output.read_text())
        self.assertEqual(self.check["conclusion"], "success")
        self.assertIn("now receiving 1% of production traffic", self.summary.read_text())
        self.assertNotIn("release traffic promote", self.summary.read_text())

    def test_reports_aborted_rollout_without_promotion_advice(self):
        probe = self.application_response

        def aborted_before_poll():
            self.staged["rollout_state"] = "aborted"
            return probe()

        self.application_response = aborted_before_poll
        result = self.run_action()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("status=verified", self.output.read_text())
        self.assertIn("http-status=200", self.output.read_text())
        self.assertEqual(self.check["conclusion"], "success")
        self.assertIn("production rollout was aborted", self.check["output"]["summary"])
        self.assertIn("production rollout was aborted", self.summary.read_text())
        self.assertNotIn("release traffic promote", self.summary.read_text())
        self.assertEqual(self.serving, OLD)

    def test_opt_in_is_sent_with_the_reviewed_stage_request(self):
        self.publish_verification_status = True
        result = self.run_action()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.submissions, 1)
        self.assertEqual(self.serving, OLD)

    def test_required_github_job_is_recorded_while_staging(self):
        self.required_github_check = ".github/workflows/ci.yml:production tests"
        result = self.run_action()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.submissions, 1)
        self.assertIn("required GitHub Actions job", self.check["output"]["summary"])
        self.assertIn("required GitHub Actions job", self.summary.read_text())
        self.assertEqual(self.probed, [CANDIDATE])
        self.assertEqual(self.serving, OLD)

    def test_failed_response_preserves_production(self):
        self.http_status = 503
        self.assertNotEqual(self.run_action().returncode, 0)
        self.assertIn("http-status=503", self.output.read_text())
        self.assertEqual(self.check["conclusion"], "failure")
        self.assertEqual(self.check["details_url"], f"{self.origin}/dashboard/releases/{CANDIDATE}")
        self.assertIn("HTTP 503", self.check["output"]["title"])
        with self.assertRaises(urllib.error.HTTPError) as rejected:
            self.promote()
        rejected.exception.close()
        self.assertEqual(self.serving, OLD)
        self.assertEqual(self.probed, [CANDIDATE])

    def test_missing_configuration_blocks_before_enqueue_and_same_commit_can_retry(self):
        self.configuration_checks = [
            {"kind": "sealed_secret", "key": "API_TOKEN", "status": "missing",
             "next_action": "Set this sealed secret for the target app and scope."},
            {"kind": "managed_postgres", "key": "DATABASE_URL", "status": "missing",
             "next_action": "Bind the database in the target scope."},
        ]
        self.assertNotEqual(self.run_action().returncode, 0)
        self.assertIn("status=configuration_blocked", self.output.read_text())
        self.assertIn("API_TOKEN missing", self.configuration_check["output"]["summary"])
        self.assertIn("DATABASE_URL missing", self.summary.read_text())
        self.assertEqual(self.submissions, 0)
        self.assertIsNone(self.staged)
        self.assertEqual(self.probed, [])
        self.configuration_checks = [{**check, "status": "present"} for check in self.configuration_checks]
        self.output.write_text("")
        result = self.run_action()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f"commit-sha={HEAD}", self.output.read_text())
        self.assertIn("configuration-status=ready", self.output.read_text())
        self.assertIn("http-status=200", self.output.read_text())
        self.assertEqual(self.submissions, 1)
        self.assertEqual(self.probed, [CANDIDATE])

    def test_configuration_change_at_submission_reports_latest_check(self):
        self.admission_checks = [{"kind": "sealed_secret", "key": "API_TOKEN",
                                  "status": "missing", "next_action": "Restore the sealed secret."}]
        self.assertNotEqual(self.run_action().returncode, 0)
        self.assertEqual(self.submissions, 1)
        self.assertIsNone(self.staged)
        self.assertIn("API_TOKEN missing", self.configuration_check["output"]["summary"])
        self.assertIn("configuration-status=blocked", self.output.read_text())

    def test_unreadable_configuration_cannot_stage(self):
        self.configuration_checks = [{"kind": "managed_postgres", "key": "DATABASE_URL", "status": "unknown"}]
        self.assertNotEqual(self.run_action().returncode, 0)
        self.assertIn("status=configuration_unknown", self.output.read_text())
        self.assertEqual(self.submissions, 0)

    def test_response_from_another_deployment_cannot_pass(self):
        self.receipt_deployment = OLD
        self.assertNotEqual(self.run_action().returncode, 0)
        self.assertIn("status=unverified", self.output.read_text())
        self.assertEqual(self.serving, OLD)

    def test_old_branch_head_is_skipped(self):
        self.github_head = "b" * 40
        self.assertEqual(self.run_action().returncode, 0)
        self.assertIn("status=skipped", self.output.read_text())
        self.assertIsNone(self.staged)


if __name__ == "__main__":
    unittest.main()
