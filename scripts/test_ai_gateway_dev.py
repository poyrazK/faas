import argparse
import hashlib
import io
import json
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

import ai_gateway_dev as dev

EXAMPLES = Path(__file__).resolve().parents[1] / "examples" / "ai-development"


class TestGatewayCI(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.suite = EXAMPLES / "suite.json"
        self.candidate = self.root / "candidate.json"
        self.candidate.write_bytes((EXAMPLES / "candidate.json").read_bytes())
        self.manifest, self.cases = dev.load_suite(self.suite)
        env = patch.dict(os.environ, {}, clear=True)
        env.start()
        self.addCleanup(env.stop)

    def test_default_is_fixture_only(self):
        self.assertEqual(self.manifest["digest"], hashlib.sha256(self.suite.read_bytes()).hexdigest())
        with patch.object(dev, "endpoint", return_value=self.manifest) as api, patch.object(dev, "request") as request:
            summary, passed = dev.check("demo", self.manifest, self.cases, self.candidate, False)
            self.assertTrue(passed)
            self.assertIn("2/2", summary)
            self.assertIn("-0.00035", summary)
            api.assert_called_once_with("demo", "/checks", "POST", self.manifest)
            request.assert_not_called()

    def test_reporting_omits_content_even_on_failure(self):
        data = json.loads(self.candidate.read_bytes())
        data["answers"]["total"]["text"] = "secret data"
        self.candidate.write_text(json.dumps(data))
        with patch.object(dev, "endpoint", return_value=self.manifest):
            summary, passed = dev.check("demo", self.manifest, self.cases, self.candidate, False)
        self.assertFalse(passed)
        self.assertIn("1/2", summary)
        self.assertNotIn("secret data", summary)
        self.assertNotIn("cart", summary)
        os.environ.update(GITHUB_STEP_SUMMARY=str(self.root / "summary"), GITHUB_REPOSITORY="owner/repo", GH_TOKEN="example")
        with patch.object(dev, "request") as request, redirect_stdout(io.StringIO()):
            dev.publish(summary, None)
            request.assert_not_called()
            dev.publish(summary, 7)
            request.assert_called_once_with("https://api.github.com/repos/owner/repo/issues/7/comments",
                                            "POST", "example", {"body": summary})
        self.assertIn(summary, (self.root / "summary").read_text())

    def test_approval_precedes_provider_access(self):
        self.candidate.write_bytes(self.suite.read_bytes() + b"\n")
        changed, cases = dev.load_suite(self.candidate)
        self.assertNotEqual(changed, self.manifest)
        with patch.object(dev, "endpoint", return_value=self.manifest), patch.object(dev, "live_case") as live:
            with self.assertRaisesRegex(ValueError, "Approval"):
                dev.check("demo", changed, cases, self.candidate, True)
            live.assert_not_called()
        invalid = json.loads(self.suite.read_bytes())
        invalid["source"] = "production"
        self.candidate.write_text(json.dumps(invalid))
        with self.assertRaises(ValueError):
            dev.load_suite(self.candidate)

    def test_live_is_explicit_and_requires_non_production(self):
        self.candidate.write_text('{"change":"model","model":"gpt-4o-mini"}')
        with patch.object(dev, "endpoint", return_value=self.manifest), patch.object(dev, "request") as request:
            with self.assertRaises(ValueError):
                dev.check("demo", self.manifest, self.cases, self.candidate, False)
            os.environ.update(GREGALE_AI_TOKEN="test", GREGALE_AI_ENVIRONMENT="production",
                              GREGALE_AI_INTEGRATION="aa87a362-6d31-43ec-a462-545ef42255d9")
            with self.assertRaisesRegex(ValueError, "preview"):
                dev.check("demo", self.manifest, self.cases, self.candidate, True)
            request.assert_not_called()
        os.environ["GREGALE_AI_ENVIRONMENT"] = "preview"
        result = ({"choices": [{"message": {"content": "empty"}}]}, "call")
        settled = {"id": "call", "environment": "preview", "status": 200, "cost_millicents": 12}
        with patch.object(dev, "endpoint", side_effect=[self.manifest, {"calls": [settled]}, {"calls": [settled]}]), \
             patch.object(dev, "request", return_value=result) as request:
            summary, passed = dev.check("demo", self.manifest, self.cases, self.candidate, True)
            self.assertIn("0.00024", summary)
            self.assertFalse(passed)
            self.assertEqual(request.call_count, 2)
            self.assertEqual(request.call_args.args[-1], "preview")
            self.assertEqual(request.call_args.args[3]["max_tokens"], 256)

    def test_one_time_secret_output(self):
        path = self.root / "token"
        args = argparse.Namespace(app="demo", name="ci", environment="development", model=["gpt-4o-mini"],
                                  budget=100, hours=1, approve_preview=False, byok=True, token_out=path)
        os.environ["OPENAI_API_KEY"] = "provider-key"
        response = {"token": "one-time-secret", "access_token": {"id": "demo"}}
        with patch.object(dev, "endpoint", return_value=response) as endpoint, redirect_stdout(io.StringIO()) as output:
            dev.issue(args)
            self.assertNotIn("one-time-secret", output.getvalue())
            self.assertNotIn("provider-key", output.getvalue())
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(path.read_text().strip(), "one-time-secret")
            with self.assertRaises(FileExistsError):
                dev.issue(args)
            endpoint.assert_called_once()
