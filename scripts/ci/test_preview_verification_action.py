"""Run the preview Action against a loopback GitHub and Gregale fixture."""

import json
import os
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


ACTION = Path(__file__).resolve().parents[2] / ".github/actions/preview-verify/src/verify.py"
REPO = "octo/shop"
ROOT = "pr-42-shop-api"
HEADS = [character * 40 for character in "abc"]
DEPLOYMENTS = [f"11111111-1111-4111-8111-{number:012d}" for number in (1, 2, 3)]
TOKEN = {capability: "fp_oidc_" + character * 48 for capability, character in (
    ("preview-read", "d"), ("preview-verify", "e"),
)}
ROUTE = f"/v1/preview/{ROOT}"


def review_url(deployment, head=None):
    query = f"?preview_head={head}" if head else ""
    return f"https://gregale.test/dashboard/apps/{ROOT}/deployments/{deployment}{query}#preview-response"


class PreviewActionTest(unittest.TestCase):
    def setUp(self):
        self.current = 0
        self.pinned_root = None
        self.advance_during_probe = False
        self.wrong_receipt = False
        self.rebuilt_head = False
        self.wrong_review_link = False
        self.extra_scope = False
        self.probes = []
        self.proofs = []
        self.exchanges = []
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.work = Path(self.directory.name)
        fixture = self

        class ControlPlane(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def write_json(self, status=200, **body):
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps(body).encode())

            def do_GET(self):
                if self.path == "/oidc?request=1&audience=gregale":
                    if self.headers.get("Authorization") != "Bearer github-request-secret":
                        return self.write_json(401)
                    return self.write_json(value="signed-github-assertion")
                if self.path == ROUTE + "/environment":
                    if self.headers.get("Authorization") != "Bearer " + TOKEN["preview-read"]:
                        return self.write_json(403)
                    return self.write_json(
                        root_slug=ROOT, repo_full_name=REPO, pr_number=42, commit_sha=HEADS[fixture.current],
                        phase="live", ready=True, members=[
                            {"slug": ROOT, "deployment_id": DEPLOYMENTS[fixture.current if fixture.pinned_root is None else fixture.pinned_root],
                             "links": {"url": f"https://{ROOT}.gregale.test"}},
                        ],
                    )
                self.write_json(404)

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                if self.path == "/v1/auth/oidc/exchange":
                    capability = body.pop("capability", "")
                    if capability not in TOKEN or body != {
                        "provider": "github", "token": "signed-github-assertion",
                        "aud": "gregale", "app": "shop-api",
                    }:
                        return self.write_json(403)
                    fixture.exchanges.append(capability)
                    scopes = [capability.replace("preview-", "previews:")]
                    if fixture.extra_scope:
                        scopes.append("deploy:write")
                    return self.write_json(bearer=TOKEN[capability], scopes=scopes, expires_in=300)
                if self.path != ROUTE + "/verify" or self.headers.get("Authorization") != "Bearer " + TOKEN["preview-verify"]:
                    return self.write_json(403)
                current = fixture.current
                deployment = DEPLOYMENTS[current if fixture.pinned_root is None else fixture.pinned_root]
                if body != {
                    "parent_app": "shop-api", "commit_sha": HEADS[current], "path": "/healthz",
                    "deployment_id": deployment,
                }:
                    return self.write_json(409)
                fixture.probes.append((HEADS[current], deployment))
                status = fixture.application_response(current)
                if fixture.advance_during_probe:
                    fixture.current += 1
                    return self.write_json(409)
                proof = dict(root_slug=ROOT, commit_sha=HEADS[current], deployment_id=deployment,
                             http_status=status, verified=(status < 300))
                if status < 300:
                    review_head = HEADS[current] if fixture.pinned_root is not None else None
                    proof["review_url"] = review_url(DEPLOYMENTS[2] if fixture.wrong_review_link else deployment, review_head)
                fixture.proofs.append(proof)
                if fixture.wrong_receipt:
                    proof = {**proof, "commit_sha": HEADS[2]}
                if fixture.rebuilt_head:
                    proof = {**proof, "deployment_id": DEPLOYMENTS[2]}
                self.write_json(**proof)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), ControlPlane)
        self.addCleanup(self.server.server_close)
        thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join)
        self.addCleanup(self.server.shutdown)

    def application_response(self, release):
        expected = 503 if release == 1 else 200
        origin = os.environ.get("GREGALE_TEST_PREVIEW_FASTAPI_URL")
        if not origin:
            return expected
        url = origin + f"/releases/{HEADS[release]}/healthz"
        request = urllib.request.Request(url, headers={"X-Fixture-Authorization": "private-preview"})
        try:
            response = urllib.request.urlopen(request, timeout=3)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            payload = json.load(response)
            if payload["release"] != HEADS[release] or response.status != expected:
                raise AssertionError("FastAPI did not serve the selected release")
            return response.status

    def run_action(self, head, fork=False):
        event = self.work / "event.json"
        event.write_text(json.dumps({
            "number": 42, "repository": {"full_name": REPO},
            "pull_request": {"head": {"sha": head, "repo": {"full_name": "fork/shop" if fork else REPO}}},
        }))
        output, summary = self.work / "output", self.work / "summary"
        output.write_text("")
        summary.write_text("")
        url = f"http://127.0.0.1:{self.server.server_port}"
        env = {
            **os.environ, "GITHUB_EVENT_PATH": str(event), "GITHUB_EVENT_NAME": "pull_request",
            "GITHUB_SHA": "0" * 40, "GITHUB_OUTPUT": str(output), "GITHUB_STEP_SUMMARY": str(summary),
            "PREVIEW_API_BASE": url, "PREVIEW_PARENT_APP": "shop-api", "PREVIEW_CHECK_PATH": "/healthz",
            "PREVIEW_WAIT_TIMEOUT": "5", "ACTIONS_ID_TOKEN_REQUEST_URL": url + "/oidc?request=1",
            "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "github-request-secret",
        }
        result = subprocess.run([sys.executable, "-I", str(ACTION)], env=env, capture_output=True, text=True, timeout=15)
        text = result.stdout + result.stderr + summary.read_text() + output.read_text()
        for secret in ("github-request-secret", "signed-github-assertion", *TOKEN.values()):
            self.assertNotIn(secret, text)
        return result.returncode, dict(line.split("=", 1) for line in output.read_text().splitlines()), text

    def test_verifies_pinned_root_for_the_current_pr_head(self):
        self.current = 2
        self.pinned_root = 0
        code, out, text = self.run_action(HEADS[2])
        self.assertEqual(code, 0, text)
        self.assertEqual(out["commit-sha"], HEADS[2])
        self.assertEqual(out["deployment-id"], DEPLOYMENTS[0])
        self.assertEqual(out["review-url"], review_url(DEPLOYMENTS[0], HEADS[2]))
        self.assertEqual(self.probes, [(HEADS[2], DEPLOYMENTS[0])])

    def test_superseded_then_failed_then_repaired_release(self):
        self.advance_during_probe = True
        code, out, text = self.run_action(HEADS[0])
        self.assertEqual(code, 1, text)
        self.assertEqual(out["status"], "superseded")
        self.assertNotIn("http-status", out)
        self.assertNotIn("preview-url", out)
        self.assertEqual(self.proofs, [])
        self.advance_during_probe = False

        code, out, text = self.run_action(HEADS[1])
        self.assertEqual(code, 1, text)
        self.assertEqual(out["status"], "failed")
        self.assertEqual((out["commit-sha"], out["deployment-id"], out["http-status"]), (HEADS[1], DEPLOYMENTS[1], "503"))
        self.assertNotIn("review-url", out)
        control_plane = f"http://127.0.0.1:{self.server.server_port}"
        self.assertEqual(
            out["deployment-url"], f"{control_plane}/dashboard/apps/{ROOT}/deployments/{DEPLOYMENTS[1]}"
        )
        self.assertIn("Deployment and logs", text)

        self.current = 2
        code, out, text = self.run_action(HEADS[2])
        self.assertEqual(code, 0, text)
        self.assertEqual(out["status"], "verified")
        self.assertEqual((out["commit-sha"], out["deployment-id"], out["http-status"]), (HEADS[2], DEPLOYMENTS[2], "200"))
        self.assertEqual(out["preview-url"], f"https://{ROOT}.gregale.test")
        self.assertEqual(out["review-url"], review_url(DEPLOYMENTS[2]))
        self.assertIn(f"[Open verified deployment]({out['review-url']})", text)
        self.assertEqual(self.probes, list(zip(HEADS, DEPLOYMENTS)))
        self.assertEqual(self.exchanges, ["preview-read", "preview-verify"] * 3)
        self.assertEqual([receipt["commit_sha"] for receipt in self.proofs], HEADS[1:])

    def test_refuses_foreign_pull_request_and_overbroad_credentials(self):
        code, _, text = self.run_action(HEADS[0], fork=True)
        self.assertEqual(code, 1, text)
        self.assertEqual(self.exchanges, [])
        self.extra_scope = True
        code, _, text = self.run_action(HEADS[0])
        self.assertEqual(code, 1, text)
        self.assertIn("scoped preview-read bearer", text)
        self.assertEqual(self.probes, [])

    def test_rejects_receipt_for_another_commit(self):
        self.wrong_receipt = True
        code, out, text = self.run_action(HEADS[0])
        self.assertEqual(code, 1, text)
        self.assertEqual(out["status"], "failed")
        self.assertNotIn("http-status", out)
        self.assertIn("did not return proof", text)

    def test_rejects_replacement_for_same_commit_and_omits_mismatched_links(self):
        self.rebuilt_head = True
        code, out, text = self.run_action(HEADS[0])
        self.assertEqual(code, 1, text)
        self.assertNotIn("review-url", out)
        self.rebuilt_head = False
        self.wrong_review_link = True
        code, out, text = self.run_action(HEADS[0])
        self.assertEqual(code, 0, text)
        self.assertNotIn("review-url", out)

    def test_successive_checks_publish_independent_review_links(self):
        code, first, text = self.run_action(HEADS[0])
        self.assertEqual(code, 0, text)
        self.current = 2
        code, second, text = self.run_action(HEADS[2])
        self.assertEqual(code, 0, text)
        self.assertEqual(first["preview-url"], second["preview-url"])
        self.assertEqual(first["review-url"], review_url(DEPLOYMENTS[0]))
        self.assertEqual(second["review-url"], review_url(DEPLOYMENTS[2]))


if __name__ == "__main__":
    unittest.main()
