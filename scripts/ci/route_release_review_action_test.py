import importlib.util
import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location(
    "route_review_action", ROOT / ".github/actions/route-release-review/src/review.py"
)
review = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(review)

BASELINE = "11111111-1111-4111-8111-111111111111"
CANDIDATE = "22222222-2222-4222-8222-222222222222"
FROM = "2026-12-01T11:00:00Z"
UNTIL = "2026-12-01T11:04:00Z"
DIGEST = "c" * 64
TOKEN = "fp_fixture_account_token"


class RouteReleaseReviewActionTest(unittest.TestCase):
    def setUp(self):
        self.temp = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.outputs = self.temp / "outputs"
        self.summary = self.temp / "summary"
        self.env = {
            "REVIEW_APP": "checkout",
            "REVIEW_ENVIRONMENT": "staging",
            "REVIEW_BASELINE": BASELINE,
            "REVIEW_CANDIDATE": CANDIDATE,
            "REVIEW_FROM": FROM,
            "REVIEW_UNTIL": UNTIL,
            "REVIEW_CLI": "gregale",
            "GREGALE_TOKEN": TOKEN,
            "GREGALE_API_URL": "https://api.gregale.dev",
            "GITHUB_OUTPUT": str(self.outputs),
            "GITHUB_STEP_SUMMARY": str(self.summary),
            "RUNNER_TEMP": str(self.temp),
        }
        self.enterContext(patch.dict(review.os.environ, self.env, clear=True))
        self.sleep = self.enterContext(patch.object(review.time, "sleep"))
        self.cli = self.enterContext(patch.object(review.subprocess, "run"))
        self.evidence = {
            "version": 1,
            "app_id": "app",
            "scope": "staging",
            "environment_id": "staging-id",
            "baseline_deployment_id": BASELINE,
            "candidate_deployment_id": CANDIDATE,
            "from": FROM,
            "until": UNTIL,
            "routes": [
                {
                    "method": "GET",
                    "path": "/healthy",
                    "verdict": {"status": "within_policy"},
                },
                {
                    "method": "GET",
                    "path": "/checkout|<script>",
                    "verdict": {
                        "status": "regressed",
                        "reason": "candidate_exceeds_budget_and_worsened",
                        "signals": [
                            {
                                "metric": "p95_ms",
                                "status": "unknown",
                                "reason": "insufficient_requests",
                            }
                        ],
                    },
                },
                {
                    "method": "GET",
                    "path": "/sparse",
                    "verdict": {
                        "status": "unknown",
                        "reason": "insufficient_shared_minutes",
                    },
                },
            ],
        }
        self.ready = dict(self.evidence, evidence_sha256=DIGEST)
        self.snapshot = {
            "evidence": self.evidence,
            "evidence_sha256": DIGEST,
            "saved_at": "2026-12-01T11:06:00Z",
        }

    @staticmethod
    def reply(data, status=0):
        return subprocess.CompletedProcess(
            [], status, json.dumps(data).encode(), TOKEN.encode()
        )

    def test_waits_for_exact_window_and_uploads_evidence_even_when_blocked(self):
        pending = dict(
            self.ready, until="2026-12-01T11:03:00Z", evidence_sha256=""
        )
        self.cli.side_effect = [
            self.reply(pending),
            self.reply(self.ready),
            self.reply(self.snapshot, 1),
        ]
        self.assertEqual(review.main(), 1)
        self.sleep.assert_called_once()
        calls = [call.args[0] for call in self.cli.call_args_list]
        self.assertEqual(calls[0], calls[1])
        self.assertEqual(
            calls[1]
            + ["--save-review", "--evidence-sha256", DIGEST, "--require-current", "--fail-on-regression", "--fail-on-incomplete"],
            calls[2],
        )
        self.assertEqual(calls[0][calls[0].index("--until") + 1], UNTIL)
        self.assertEqual(calls[0][calls[0].index("--environment") + 1], "staging")
        output = self.outputs.read_text()
        [artifact] = self.temp.glob("*/route-review.json")
        self.assertIn(f"evidence-path={artifact}", output)
        self.assertIn("status=blocked", output)
        self.assertEqual(json.loads(artifact.read_text()), self.snapshot)
        summary = self.summary.read_text()
        self.assertIn(
            f"https://gregale.dev/dashboard/releases/{CANDIDATE}",
            summary,
        )
        self.assertIn("Environment ID `staging-id`", summary)
        self.assertIn("/checkout&#124;&lt;script&gt;", summary)
        self.assertIn("Regressed", summary)
        self.assertIn("p95 ms (insufficient requests)", summary)
        self.assertIn("insufficient shared minutes", summary)
        for content in (output, summary, artifact.read_text()):
            self.assertNotIn(TOKEN, content)

    def test_passes_and_supports_the_explicit_default_scope(self):
        self.evidence.update(
            scope="default", environment_id=None, routes=self.evidence["routes"][:1]
        )
        self.ready.update(self.evidence)
        with patch.dict(review.os.environ, {"REVIEW_ENVIRONMENT": "default"}):
            self.cli.side_effect = [self.reply(self.ready), self.reply(self.snapshot)]
            self.assertEqual(review.main(), 0)
        self.assertIn("--scope", self.cli.call_args.args[0])
        self.assertNotIn("--environment", self.cli.call_args.args[0])
        self.assertIn("status=passed", self.outputs.read_text())

    def test_release_link_uses_the_selected_installation(self):
        origin = "https://gregale-staging.example:9443"
        expected = f"{origin}/dashboard/releases/{CANDIDATE}"
        self.cli.side_effect = [self.reply(self.ready), self.reply(self.snapshot)]
        with patch.dict(review.os.environ, {"GREGALE_API_URL": origin + "/", "REVIEW_MODE": "report-only"}):
            self.assertEqual(review.main(), 0)
        self.assertIn(f"release-url={expected}\n", self.outputs.read_text())
        self.assertIn(f"[Candidate release]({expected})", self.summary.read_text())

    def test_selects_gate_flags_and_keeps_the_saved_findings(self):
        artifact_names = set()
        for mode, flags, code, status, summary_status in (
            ("report-only", [], 0, "passed", "Reported"),
            ("regression-only", ["--require-current", "--fail-on-regression"], 1, "blocked", "Blocked"),
            (
                "strict",
                ["--require-current", "--fail-on-regression", "--fail-on-incomplete"],
                1,
                "blocked",
                "Blocked",
            ),
        ):
            with self.subTest(mode=mode):
                self.cli.reset_mock()
                self.outputs.write_text("")
                self.summary.write_text("")
                self.cli.side_effect = [
                    self.reply(self.ready),
                    self.reply(self.snapshot, code),
                ]
                with patch.dict(review.os.environ, {"REVIEW_MODE": mode}):
                    self.assertEqual(review.main(), code)
                read, save = [call.args[0] for call in self.cli.call_args_list]
                self.assertEqual(save, read + ["--save-review", "--evidence-sha256", DIGEST, *flags])
                outputs = dict(
                    line.split("=", 1) for line in self.outputs.read_text().splitlines()
                )
                self.assertEqual(outputs["status"], status)
                self.assertEqual(outputs["evidence-sha256"], DIGEST)
                artifact = Path(outputs["evidence-path"])
                name = outputs["artifact-name"]
                self.assertTrue(name.startswith(f"route-review-{CANDIDATE}-{BASELINE}-{DIGEST}-"))
                self.assertNotIn(name, artifact_names)
                artifact_names.add(name)
                self.assertEqual(json.loads(artifact.read_text()), self.snapshot)
                summary = self.summary.read_text()
                self.assertIn(f"**{summary_status}**", summary)
                self.assertIn(f"Mode `{mode}`", summary)
                self.assertIn("Regressed", summary)
                self.assertIn("insufficient shared minutes", summary)

    def test_report_only_fails_when_save_fails(self):
        self.cli.side_effect = [self.reply(self.ready), self.reply(self.snapshot, 1)]
        with patch.dict(review.os.environ, {"REVIEW_MODE": "report-only"}):
            self.assertEqual(review.main(), 1)
        self.assertIn("status=failed", self.outputs.read_text())
        self.assertNotIn("evidence-path=", self.outputs.read_text())
        self.assertIn("could not save the review", self.summary.read_text())

    def test_reloads_the_fixed_window_after_a_stale_save(self):
        problem = {"status": 409, "code": "conflict", "title": "Route review evidence changed"}
        conflict = subprocess.CompletedProcess([], 5, b"", json.dumps(problem).encode())
        refreshed_digest = "d" * 64
        self.cli.side_effect = [
            self.reply(self.ready), conflict,
            self.reply(dict(self.ready, evidence_sha256=refreshed_digest)),
            self.reply(dict(self.snapshot, evidence_sha256=refreshed_digest)),
        ]
        self.assertEqual(review.main(), 0)
        self.sleep.assert_called_once()
        read, save, read_again, save_again = [call.args[0] for call in self.cli.call_args_list]
        self.assertEqual(read, read_again)
        self.assertEqual(save_again, [refreshed_digest if arg == DIGEST else arg for arg in save])
        self.assertIn("status=passed", self.outputs.read_text())

    def test_does_not_retry_an_unrelated_save_conflict(self):
        problem = {"status": 409, "code": "conflict", "title": "Environment changed"}
        conflict = subprocess.CompletedProcess([], 5, b"", json.dumps(problem).encode())
        self.cli.side_effect = [self.reply(self.ready), conflict]
        self.assertEqual(review.main(), 1)
        self.assertEqual(self.cli.call_count, 2)
        self.sleep.assert_not_called()
        self.assertIn("status=failed", self.outputs.read_text())

    def test_rejects_invalid_modes_before_running_cli(self):
        for mode in ("", "warn"):
            with self.subTest(mode=mode):
                with patch.dict(review.os.environ, {"REVIEW_MODE": mode}):
                    self.assertEqual(review.main(), 1)
                self.cli.assert_not_called()
                self.assertIn("status=failed", self.outputs.read_text())

    def test_rejects_partial_minutes_before_running_cli(self):
        for name, value in (
            ("REVIEW_FROM", "2026-12-01T11:00:01Z"),
            ("REVIEW_UNTIL", "2026-12-01T11:03:59Z"),
            ("REVIEW_UNTIL", "2026-12-01T11:04:00.000000001Z"),
        ):
            with self.subTest(name=name, value=value), patch.dict(review.os.environ, {name: value}):
                self.assertEqual(review.main(), 1)
        self.cli.assert_not_called()
        self.assertIn("whole UTC minutes", self.summary.read_text())

    def test_rejects_out_of_scope_review_and_unconfigured_budgets(self):
        for report, error in (
            (dict(self.ready, scope="production"), "different release pair"),
            (
                dict(self.ready, reason="budgets_unconfigured", routes=[]),
                "no enabled route budgets",
            ),
        ):
            with self.subTest(error=error):
                self.cli.reset_mock()
                self.cli.return_value = self.reply(report)
                self.assertEqual(review.main(), 1)
                self.cli.assert_called_once()
                self.assertIn(error, self.summary.read_text())
                self.assertFalse(list(self.temp.glob("*/route-review.json")))

    def test_stops_polling_at_the_deadline(self):
        self.cli.return_value = self.reply(dict(self.ready, evidence_sha256=""))
        with patch.object(review.time, "monotonic", side_effect=[0, 20, 20, review.SETTLEMENT_TIMEOUT - 1, review.SETTLEMENT_TIMEOUT]):
            self.assertEqual(review.main(), 1)
        self.cli.assert_called_once()
        self.sleep.assert_called_once_with(1)
        self.assertIn("did not settle", self.summary.read_text())

    def test_retries_throttled_read_and_timed_out_pinned_save(self):
        self.cli.side_effect = [
            subprocess.CompletedProcess([], 3, b"", json.dumps({
                "status": 429, "code": "rate_limited", "retry_after_seconds": 18,
            }).encode()),
            self.reply(self.ready),
            subprocess.TimeoutExpired("gregale", review.CLI_TIMEOUT),
            self.reply(self.snapshot, 1),
        ]
        self.assertEqual(review.main(), 1)
        read, read_retry, save, save_retry = [call.args[0] for call in self.cli.call_args_list]
        self.assertEqual(read, read_retry)
        self.assertEqual(save, save_retry)
        self.assertIn(DIGEST, save)
        self.assertEqual([call.args[0] for call in self.sleep.call_args_list], [18, review.POLL_INTERVAL])
        self.assertIn("status=blocked", self.outputs.read_text())
        self.assertEqual(len(list(self.temp.glob("*/route-review.json"))), 1)

    def test_temporary_failures_stop_at_the_deadline(self):
        self.cli.return_value = subprocess.CompletedProcess([], 3, b"", b'{"status":503}')
        with patch.object(review.time, "monotonic", side_effect=[0, 20, 20, review.SETTLEMENT_TIMEOUT - 1, review.SETTLEMENT_TIMEOUT]):
            self.assertEqual(review.main(), 1)
        self.cli.assert_called_once()
        self.sleep.assert_called_once_with(1)
        self.assertIn("before the polling deadline", self.summary.read_text())

    def test_retries_internal_errors_and_keeps_the_pinned_digest(self):
        failure = subprocess.CompletedProcess([], 3, b"", b'{"status":500,"code":"internal_error"}')
        self.cli.side_effect = [
            failure,
            self.reply(dict(self.evidence, status="ready")),
            failure,
            self.reply(self.ready),
            failure,
            self.reply(self.snapshot),
        ]
        self.assertEqual(review.main(review.prepare), 0)
        self.assertEqual(review.main(), 0)
        prepare, prepare_retry, read, read_retry, save, save_retry = [call.args[0] for call in self.cli.call_args_list]
        self.assertEqual(prepare, prepare_retry)
        self.assertEqual(read, read_retry)
        self.assertEqual(save, save_retry)
        self.assertIn(DIGEST, save_retry)
        self.assertEqual(self.sleep.call_count, 3)
        self.assertIn("status=passed", self.outputs.read_text())

    def test_retries_proxy_errors_during_preparation_read_and_save(self):
        def proxy_error(status):
            return subprocess.CompletedProcess(
                [], 3, b"",
                json.dumps({"status": status, "code": "http_error", "retry_after_seconds": 120}).encode(),
            )

        self.cli.side_effect = [
            proxy_error(522),
            self.reply(dict(self.evidence, status="ready")),
            proxy_error(524),
            self.reply(self.ready),
            proxy_error(520),
            self.reply(self.snapshot),
        ]
        self.assertEqual(review.main(review.prepare), 0)
        self.assertEqual(review.main(), 0)
        prepare, prepare_retry, read, read_retry, save, save_retry = [call.args[0] for call in self.cli.call_args_list]
        self.assertEqual(prepare, prepare_retry)
        self.assertEqual(read, read_retry)
        self.assertEqual(save, save_retry)
        self.assertIn(DIGEST, save_retry)
        self.assertEqual([call.args[0] for call in self.sleep.call_args_list], [120, 120, 120])
        self.assertIn("status=passed", self.outputs.read_text())

    def test_does_not_retry_a_proxy_tls_failure(self):
        self.cli.return_value = subprocess.CompletedProcess([], 3, b"", b'{"status":526,"code":"http_error"}')
        self.assertEqual(review.main(), 1)
        self.cli.assert_called_once()
        self.sleep.assert_not_called()

    def test_does_not_retry_a_forbidden_review_read(self):
        self.cli.return_value = subprocess.CompletedProcess([], 6, b"", b'{"status":403,"code":"forbidden"}')
        self.assertEqual(review.main(), 1)
        self.cli.assert_called_once()
        self.sleep.assert_not_called()
        self.assertIn("status=failed", self.outputs.read_text())

    def test_rejects_a_non_snapshot_save_failure_without_leaking_cli_output(self):
        self.cli.side_effect = [
            self.reply(self.ready),
            subprocess.CompletedProcess([], 1, b"", TOKEN.encode()),
        ]
        self.assertEqual(review.main(), 1)
        self.assertNotIn(TOKEN, self.summary.read_text())
        self.assertFalse(list(self.temp.glob("*/route-review.json")))

    def test_rejects_a_receipt_for_a_different_window(self):
        wrong = dict(
            self.snapshot,
            evidence=dict(self.evidence, until="2026-12-01T11:03:00Z"),
        )
        self.cli.side_effect = [self.reply(self.ready), self.reply(wrong, 1)]
        self.assertEqual(review.main(), 1)
        self.assertIn("status=failed", self.outputs.read_text())
        self.assertFalse(list(self.temp.glob("*/route-review.json")))

    def test_rejects_a_receipt_for_a_different_digest(self):
        self.cli.side_effect = [self.reply(self.ready), self.reply(dict(self.snapshot, evidence_sha256="d" * 64))]
        self.assertEqual(review.main(), 1)
        self.assertIn("status=failed", self.outputs.read_text())
        self.assertFalse(list(self.temp.glob("*/route-review.json")))

    def test_rejects_insecure_remote_api_before_running_cli(self):
        with patch.dict(
            review.os.environ, {"GREGALE_API_URL": "http://api.example.test"}
        ):
            self.assertEqual(review.main(), 1)
        self.cli.assert_not_called()
        self.assertIn("HTTPS API origin", self.summary.read_text())

    def test_delays_gate_while_telemetry_is_pending(self):
        pending = dict(self.ready, routes=[{
            "method": "GET",
            "path": "/checkout",
            "verdict": {
                "status": "unknown",
                "reason": "telemetry_unavailable",
                "telemetry_gaps": ["telemetry_ingestion_pending"],
            },
        }])
        self.cli.side_effect = [
            self.reply(pending),
            self.reply(self.ready),
            self.reply(dict(self.snapshot, evidence=pending)),
            self.reply(self.ready),
            self.reply(self.snapshot, 1),
        ]
        with patch.dict(review.os.environ, {"REVIEW_MODE": "regression-only"}):
            self.assertEqual(review.main(), 1)
        self.assertEqual(self.sleep.call_count, 2)
        calls = [call.args[0] for call in self.cli.call_args_list]
        self.assertEqual(calls[0], calls[1])
        self.assertEqual(calls[1], calls[3])
        self.assertEqual(calls[2], calls[4])
        self.assertIn("--save-review", calls[4])
        self.assertIn("status=blocked", self.outputs.read_text())

    def test_prepares_window_from_compact_deploy_id_after_settlement(self):
        self.cli.side_effect = [
            self.reply(dict(self.evidence, status="open_window")),
            self.reply(dict(self.evidence, status="ready")),
        ]
        with patch.dict(
            review.os.environ, {"REVIEW_CANDIDATE": CANDIDATE.replace("-", "")}
        ):
            self.assertEqual(review.main(review.prepare), 0)
        self.sleep.assert_called_once()
        for call in self.cli.call_args_list:
            self.assertEqual(
                call.args[0],
                [
                    "gregale",
                    "api",
                    "route",
                    "reviews",
                    "prepare",
                    "checkout",
                    "--candidate",
                    CANDIDATE,
                    "--environment",
                    "staging",
                    "--json",
                ],
            )
        self.assertEqual(
            self.outputs.read_text().splitlines(),
            [
                "status=ready",
                f"baseline={BASELINE}",
                f"candidate={CANDIDATE}",
                f"from={FROM}",
                f"until={UNTIL}",
            ],
        )

    def test_preparation_reports_unavailable_or_ambiguous_windows_without_inputs(self):
        for status in ("window_unavailable", "missing_baseline", "ambiguous_baseline", "insufficient_shared_minutes", "budgets_unconfigured"):
            with self.subTest(status=status):
                self.outputs.write_text("")
                self.cli.reset_mock()
                self.cli.return_value = self.reply(dict(self.evidence, status=status))
                self.assertEqual(review.main(review.prepare), 1)
                self.cli.assert_called_once()
                self.assertEqual(self.outputs.read_text(), f"status={status}\n")
                if status == "budgets_unconfigured":
                    self.assertIn("no enabled route budgets", self.summary.read_text())

    def test_preparation_times_out_with_open_window_status(self):
        self.cli.return_value = self.reply(dict(self.evidence, status="open_window"))
        with (
            patch.dict(review.os.environ, {"REVIEW_ROLLOUT_TIMEOUT_SECONDS": "0"}),
            patch.object(review.time, "monotonic", side_effect=[0, 20, 20, review.SETTLEMENT_TIMEOUT - 1, review.SETTLEMENT_TIMEOUT]),
        ):
            self.assertEqual(review.main(review.prepare), 1)
        self.assertEqual(self.outputs.read_text(), "status=open_window\n")
        self.sleep.assert_called_once_with(1)

    def test_preparation_retries_temporary_capacity_failure(self):
        self.cli.side_effect = [
            subprocess.CompletedProcess([], 3, b"", b'{"status":503,"code":"capacity_unavailable"}'),
            self.reply(dict(self.evidence, status="ready")),
        ]
        self.assertEqual(review.main(review.prepare), 0)
        self.assertEqual(self.cli.call_count, 2)
        self.sleep.assert_called_once_with(review.POLL_INTERVAL)
        self.assertIn("status=ready", self.outputs.read_text())

    def test_preparation_allows_rollout_time_before_settlement(self):
        elapsed = 0
        ready_at = 10 * 60 + 27 * 60 + 20

        def sleep(seconds):
            nonlocal elapsed
            elapsed += seconds

        def read_window(*args, **kwargs):
            status = "ready" if elapsed >= ready_at else "open_window"
            return self.reply(dict(self.evidence, status=status))

        self.sleep.side_effect = sleep
        self.cli.side_effect = read_window
        with patch.object(review.time, "monotonic", side_effect=lambda: elapsed):
            self.assertEqual(review.main(review.prepare), 0)
        self.assertIn("status=ready", self.outputs.read_text())
        self.assertGreater(elapsed, review.SETTLEMENT_TIMEOUT)

    def test_preparation_rejects_a_negative_rollout_timeout(self):
        with patch.dict(review.os.environ, {"REVIEW_ROLLOUT_TIMEOUT_SECONDS": "-1"}):
            self.assertEqual(review.main(review.prepare), 1)
        self.cli.assert_not_called()
        self.assertIn("nonnegative number of seconds", self.summary.read_text())

    def test_preparation_rejects_a_different_scope(self):
        self.cli.return_value = self.reply(
            dict(self.evidence, scope="production", status="ready")
        )
        self.assertEqual(review.main(review.prepare), 1)
        self.assertEqual(self.outputs.read_text(), "status=failed\n")


if __name__ == "__main__":
    unittest.main()
