"""Offline contracts. Fixture results never count as published evidence."""
import contextlib
import io
import json
import os
import sys
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import qualify_git_preview as q

SOURCE = "https://github.com/acme/fastapi"
SHA = "a" * 40
DEPLOYMENT = "88888888-7777-6666-5555-444444444444"
BASE = dict(operation_id="private-review", repository_url=SOURCE, commit_sha=SHA, framework="fastapi",
            visibility="internal", preview_app="repo-preview-one", check_path="/ready")
ROW = dict(BASE, deployment_id=DEPLOYMENT, status="pending")
PROOF = dict(root_slug=ROW["preview_app"], commit_sha=SHA, deployment_id=DEPLOYMENT, http_status=200,
             verified=True, checked_path="/ready")


class Qualification(unittest.TestCase):
    def setUp(self):
        self.clients, self.applies = [], 0
        self.prior = []
        self.history = [{"id": DEPLOYMENT, "commit_sha": SHA}]
        self.recovered = [ROW]
        self.proof = PROOF.copy()
        self.probe = {"deployment_id": DEPLOYMENT, "http_status": 200}
        self.review = dict(BASE, status="review_required")

    def connect(self, token, account):
        self.clients.append(object())
        return self.clients[-1]

    def call(self, client, tool, **args):
        if tool == q.SEARCH:
            return {"results": [{"page": "pr-preview-create", "snippet": args["query"]}]}
        if tool == q.LIST:
            self.assertEqual(args, {"source": SOURCE})
            return {"items": self.prior if client is self.clients[0] else self.recovered}
        if tool == q.PLAN:
            self.assertIs(client, self.clients[0])
            return self.review
        if tool == q.HISTORY:
            self.assertIs(client, self.clients[1])
            return {"items": self.history}
        self.assertEqual(tool, q.CONTINUE)
        self.assertEqual(args["operation_id"], BASE["operation_id"])
        if args.get("apply"):
            self.assertIs(client, self.clients[0])
            self.applies += 1
            return ROW
        self.assertIs(client, self.clients[1])
        self.assertTrue(args["fresh_probe"])
        return dict(ROW, verified=True, status="verified", proof=self.proof, verification=self.probe)

    def run_fixture(self):
        report = {}
        with patch.object(q, "connect", self.connect), patch.object(q, "call", self.call):
            q.hosted("gmcp_at_fixture", "test", SOURCE, SHA, report)
        return report

    def test_reconnect(self):
        report = self.run_fixture()
        self.assertEqual((len(self.clients), self.applies, report["deployments"]), (2, 1, 1))
        self.assertNotIn(BASE["operation_id"], json.dumps(report))
        self.assertTrue(report["fresh_submission"] and report["fresh_probe"])

    def test_retry_does_not_submit(self):
        self.prior = [ROW]
        self.assertTrue(self.run_fixture()["recovered_existing"])
        self.assertEqual(self.applies, 0)

    def test_saved_proof_is_not_a_fresh_probe(self):
        self.recovered = self.prior = [dict(ROW, status="verified", verified=True, proof=self.proof)]
        self.probe = None
        with self.assertRaisesRegex(q.release.QualificationError, "fresh_probe_missing_or_mismatched"):
            self.run_fixture()
        self.assertEqual(self.applies, 0)

    def test_new_probe_on_recovered_release(self):
        self.recovered = self.prior = [dict(ROW, status="verified", verified=True, proof=self.proof)]
        report = self.run_fixture()
        self.assertTrue(report["saved_proof_recovered"] and report["fresh_probe"])
        self.assertFalse(report["fresh_submission"])
        self.assertEqual(self.applies, 0)

    def test_new_probe_wrong_release(self):
        self.probe["deployment_id"] = "other"
        with self.assertRaisesRegex(q.release.QualificationError, "fresh_probe_missing_or_mismatched"):
            self.run_fixture()

    def test_duplicate(self):
        self.history *= 2
        with self.assertRaisesRegex(q.release.QualificationError, "unexpected_deployment_history"):
            self.run_fixture()

    def test_wrong_proof(self):
        self.proof["deployment_id"] = "other"
        with self.assertRaisesRegex(q.release.QualificationError, "exact_response_mismatch"):
            self.run_fixture()

    def test_ambiguous(self):
        self.recovered *= 2
        with self.assertRaisesRegex(q.release.QualificationError, "ambiguous_recovery"):
            self.run_fixture()

    def test_unapproved_commit(self):
        self.review["commit_sha"] = "b" * 40
        with self.assertRaisesRegex(q.release.QualificationError, "unexpected_private_release"):
            self.run_fixture()
        self.assertEqual(self.applies, 0)

    def test_credentials_or_response_never_in_evidence(self):
        stream = io.StringIO()
        with patch.object(sys, "argv", ["check", "hosted", "--release", "v1.0.0"]), \
             patch.object(q, "hosted", side_effect=RuntimeError("private data")), contextlib.redirect_stdout(stream):
            self.assertEqual(q.main(), 1)
        self.assertNotIn("private data", stream.getvalue())

    def test_missing_fixture_blocks(self):
        with self.assertRaises(q.release.QualificationError) as exc:
            q.hosted("", "", "", "", {})
        self.assertEqual(exc.exception.status, "blocked")

    def test_channel_drift_is_independent_of_curl(self):
        def prepare(tag, work, artifact):
            artifact.update(cli_sha256="digest", cli_source_sha=SHA)

        def run(args, **kwargs):
            self.assertNotIn("PREVIEW_OAUTH_TOKEN", kwargs["env"])
            if args[0] == "npm":
                prefix = Path(args[args.index("--prefix") + 1])
                package = prefix / "lib/node_modules/gregale"
                package.mkdir(parents=True)
                (package / "package.json").write_text('{"version":"0.9.0"}')
                self.assertIn("gregale@latest", args)
            out = json.dumps({"version": "v1.0.0", "git_sha": SHA}) if "version" in args else "--source-root GITHUB_URL --resume"
            return SimpleNamespace(stdout=out)

        report = {}
        with patch.dict(os.environ, PREVIEW_OAUTH_TOKEN=""), patch.object(q.release, "prepare_cli", prepare), \
             patch.object(q.release, "digest", return_value="digest"), patch.object(q.subprocess, "run", run):
            with self.assertRaisesRegex(q.release.QualificationError, "channel_check_failed"):
                q.channels("v1.0.0", report)
        self.assertEqual((report["curl"], report["npm"]), ("passed", "npm_channel_mismatch"))

    def test_catalog_discovery_checks_more_than_the_first_page(self):
        class Client:
            def rpc(self, method, params):
                if method == "initialize":
                    return {}, []
                if not params:
                    return {"tools": [{"name": q.PLAN}], "nextCursor": "tail"}, []
                return {"tools": [{"name": key} for key in q.TOOLS - {q.PLAN}]}, []

            def call(self, name, args):
                return {"structuredContent": {"account": {"id": "test"}, "read_only": False}}, []

        with patch.object(q, "MCP", return_value=Client()):
            self.assertIsInstance(q.connect("fixture", "test"), Client)
            with self.assertRaisesRegex(q.release.QualificationError, "unexpected_fixture_account"):
                q.connect("fixture", "different")

    def test_installer_has_no_oauth_access(self):
        with patch.dict(os.environ, PREVIEW_OAUTH_TOKEN="fixture"):
            with self.assertRaisesRegex(q.release.QualificationError, "separate_oauth"):
                q.channels("v1.0.0", {})


if __name__ == "__main__":
    unittest.main()
