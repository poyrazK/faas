"""Check browser workflow results without a GitHub or Gregale connection."""

import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


ACTION = Path(__file__).resolve().parents[2] / ".github/actions/preview-browser-check/src/check.py"
SPEC = importlib.util.spec_from_file_location("gregale_browser_check", ACTION)
browser_check = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(browser_check)

HEAD = "a" * 40
DEPLOYMENT = "33333333-3333-4333-8333-333333333333"
PRODUCTION = {"deployment_id": DEPLOYMENT, "github_deployment_id": 7, "spec": "tests/production.spec.ts"}
PREVIEW = {"deployment_id": DEPLOYMENT, "github_deployment_id": 8, "pr_number": 9}
GRANT = {"check": {"deployment_id": DEPLOYMENT, "commit_sha": HEAD}, "access_url": "https://fixture.example"}
CHANGED = {"code": "staged_browser_check_target_changed"}
SUPERSEDED = {"code": "preview_browser_check_superseded"}


class PreviewBrowserCheckActionTest(unittest.TestCase):
    def test_granted_probe_path_reaches_browser_setup(self):
        result = {"check": {"outcome": "passed"}}
        with (
            patch.object(browser_check, "deployment_event", return_value=(HEAD, PRODUCTION.copy())),
            patch.object(browser_check, "exchange", side_effect=[(200, {**GRANT, "probe_path": "/healthz"}), (200, result)]),
            patch.object(browser_check, "mask_access_url"),
            patch.object(browser_check, "run_playwright", return_value=(DEPLOYMENT, "")) as playwright,
            patch.dict(browser_check.os.environ, {"GITHUB_STEP_SUMMARY": ""}),
        ):
            self.assertEqual(browser_check.main(), 0)
            self.assertEqual(playwright.call_args.kwargs["probe_path"], "/healthz")

    def test_browser_probes_configured_routes_and_checks_exact_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            module = root / "node_modules" / "@playwright" / "test"
            module.mkdir(parents=True)
            (module / "index.js").write_text("""
exports.chromium = {launch: async () => ({
  close: async () => {},
  newContext: async () => ({
    request: {post: async () => ({status: () => 204})},
    storageState: async () => {},
    newPage: async () => {
      let onResponse;
      return {
        waitForResponse: predicate => new Promise(resolve => {
          onResponse = response => { if (predicate(response)) resolve(response); };
        }),
        goto: async url => {
          const probes = {
            "https://web.example/": "web-id",
            "https://api.example/healthz": "api-id",
          };
          onResponse({url: () => url, headerValue: async () => probes[url]});
        },
        close: async () => {},
      };
    },
  }),
})};
""", encoding="utf-8")
            settings = {"directory": directory, "parent": "api", "accessURL": "https://api.example/redeem#token",
                        "deploymentID": "api-id", "probePath": "/healthz"}
            workloads = [
                {"parent_app": "web", "access_url": "https://web.example/redeem#token", "deployment_id": "web-id"},
                {"parent_app": "api", "access_url": settings["accessURL"], "deployment_id": "api-id", "probe_path": "/healthz"},
            ]
            for payload, expected in (
                (settings, "api-id"),
                ({**settings, "workloads": workloads}, '["web-id","api-id"]'),
                ({**settings, "probePath": "/"}, ""),
                ({**settings, "deploymentID": "different"}, ""),
                ({**settings, "probePath": "//web.example/"}, ""),
            ):
                with self.subTest(payload=payload):
                    result = subprocess.run(["node", str(ACTION.with_name("prepare.cjs"))], cwd=root,
                                            input=json.dumps(payload), capture_output=True, text=True, timeout=5)
                    self.assertEqual(result.returncode, 0 if expected else 1)
                    self.assertEqual(result.stdout, expected)

    def test_rejected_production_grant_fails_before_playwright(self):
        for problem in (CHANGED, SUPERSEDED, {}):
            with self.subTest(problem=problem):
                with (
                    patch.object(browser_check, "deployment_event", return_value=(HEAD, PRODUCTION.copy())),
                    patch.object(browser_check, "exchange", return_value=(409, problem)),
                    patch.object(browser_check, "run_playwright") as playwright,
                ):
                    with self.assertRaisesRegex(browser_check.BrowserCheckRejected, "before Playwright ran"):
                        browser_check.main()
                    playwright.assert_not_called()

    def test_production_rerun_reuses_only_an_exact_passing_receipt(self):
        passed = {
            "deployment_id": DEPLOYMENT,
            "commit_sha": HEAD,
            "outcome": "passed",
            "observed_deployment_id": DEPLOYMENT,
            "workflow_run_id": "123",
        }
        for check, access, accepted in (
            (passed, "", True),
            ({**passed, "observed_deployment_id": ""}, "", False),
            ({**passed, "workflow_run_id": "124"}, "", False),
            (passed, "https://fixture.example", False),
        ):
            with self.subTest(check=check, access=access):
                with (
                    patch.object(browser_check, "deployment_event", return_value=(HEAD, PRODUCTION.copy())),
                    patch.object(browser_check, "exchange", return_value=(200, {"check": check, "access_url": access})) as exchange,
                    patch.dict(browser_check.os.environ, {"GITHUB_RUN_ID": "123", "GITHUB_STEP_SUMMARY": ""}),
                    patch.object(browser_check, "run_playwright") as playwright,
                ):
                    if accepted:
                        self.assertEqual(browser_check.main(), 0)
                    else:
                        with self.assertRaises(browser_check.BrowserCheckRejected):
                            browser_check.main()
                    exchange.assert_called_once()
                    playwright.assert_not_called()

    def test_rejected_production_result_fails_after_playwright(self):
        for problem in (CHANGED, SUPERSEDED, {}):
            with self.subTest(problem=problem):
                with (
                    patch.object(browser_check, "deployment_event", return_value=(HEAD, PRODUCTION.copy())),
                    patch.object(browser_check, "exchange", side_effect=[(200, GRANT), (409, problem)]),
                    patch.object(browser_check, "mask_access_url"),
                    patch.object(browser_check, "run_playwright", return_value=(DEPLOYMENT, "")) as playwright,
                ):
                    with self.assertRaisesRegex(browser_check.BrowserCheckRejected, "did not record"):
                        browser_check.main()
                    playwright.assert_called_once()

    def test_obsolete_pr_events_and_results_can_be_skipped(self):
        for responses, played in (
            ([(409, SUPERSEDED)], False),
            ([(409, {"code": "preview_not_ready"})], False),
            ([(200, GRANT), (409, SUPERSEDED)], True),
        ):
            with self.subTest(responses=responses):
                with (
                    patch.object(browser_check, "deployment_event", return_value=(HEAD, PREVIEW.copy())),
                    patch.object(browser_check, "exchange", side_effect=responses),
                    patch.object(browser_check, "mask_access_url"),
                    patch.object(browser_check, "run_playwright", return_value=(DEPLOYMENT, "")) as playwright,
                ):
                    self.assertEqual(browser_check.main(), 0)
                    self.assertEqual(playwright.called, played)

    def test_recorded_browser_failure_stays_a_failed_job(self):
        with (
            patch.object(browser_check, "deployment_event", return_value=(HEAD, PRODUCTION.copy())),
            patch.object(browser_check, "exchange", side_effect=[(200, GRANT), (200, {"check": {"outcome": "failed"}})]),
            patch.object(browser_check, "mask_access_url"),
            patch.object(browser_check, "run_playwright", return_value=(DEPLOYMENT, "Check FastAPI docs")),
            patch.dict(browser_check.os.environ, {"GITHUB_STEP_SUMMARY": ""}),
        ):
            self.assertEqual(browser_check.main(), 1)


if __name__ == "__main__":
    unittest.main()
