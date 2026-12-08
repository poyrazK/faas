"""Check browser workflow results without a GitHub or Gregale connection."""

import importlib.util
from pathlib import Path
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
