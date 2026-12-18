import unittest
from unittest.mock import patch
from uuid import uuid4

from ai_task_review import summary


class ReviewTest(unittest.TestCase):
    def test_quality_comparison_requires_server_and_job_flags(self):
        deploy = str(uuid4())
        metric = dict(tasks=1000, completed=900, completion_percent=90, quality_percent=99,
                      outcome_coverage_percent=100, ai_millicents_per_completion=10000,
                      p95_completion_ms=1000)
        rec = dict(action="suggest_candidate", reasons=[], estimated_savings_millicents_per_completion=400,
                   lower_95_millicents=100, upper_95_millicents=700)
        data = dict(rollout=dict(config=dict(deployment_id=deploy, max_pass_loss_pp=4),
                                 revision=1, state="running"),
                    control_fallback_percent=0, candidate_fallback_percent=0,
                    report=dict(control=metric, candidate=metric, recommendation=rec))
        with patch.dict("os.environ", GREGALE_AI_COST_PER_QUALITY_PASS="true"):
            self.assertNotIn("cost per quality pass", summary(data, deploy))
        data["quality_cost"] = dict(
            control=dict(tasks=1000, passed=891, pass_percent=89.1, millicents_per_pass=10101),
            candidate=dict(tasks=1000, passed=828, pass_percent=82.8, millicents_per_pass=10434.8),
            action="keep_control", pass_gap_pp=-6.3, pass_gap_lower_95_pp=-9.4,
            pass_gap_upper_95_pp=-3.3, savings_millicents_per_pass=-333.8,
            lower_95_millicents=-710, upper_95_millicents=42,
            break_even_status="more_passes", passes_to_beat_control=856, additional_passes=28,
            reasons=["pass_loss_not_ruled_out", "private text"], trace="private text")
        with patch.dict("os.environ", GREGALE_AI_COST_PER_QUALITY_PASS="false"):
            self.assertNotIn("cost per quality pass", summary(data, deploy))
        with patch.dict("os.environ", GREGALE_AI_COST_PER_QUALITY_PASS="true"):
            text = summary(data, deploy)
            self.assertIn("Live rule · Suggest candidate · Proposed rule · Keep control", text)
            self.assertIn("856 passes to beat control (28 more)", text)
            self.assertIn("-6.30 pp", text)
            self.assertNotIn("private text", text)
            data["quality_cost"].update(action="inconclusive", lower_95_millicents=None,
                                        upper_95_millicents=None, break_even_status="unknown")
            self.assertIn("Break-even unavailable", summary(data, deploy))

    def test_fallback_summary_requires_server_and_job_flags(self):
        deploy = str(uuid4())
        metrics = dict(tasks=100, completed=100, completion_percent=100, quality_percent=95,
                       quality_passed=95, outcome_coverage_percent=100, ai_millicents_per_completion=38000,
                       p95_completion_ms=200)
        rec = dict(action="keep_control", reasons=[], estimated_savings_millicents_per_completion=None,
                   lower_95_millicents=None, upper_95_millicents=None)
        data = dict(rollout=dict(config=dict(deployment_id=deploy), revision=1, state="running"),
                    control_fallback_percent=4, candidate_fallback_percent=4,
                    report=dict(control=metrics, candidate=metrics, recommendation=rec))
        with patch.dict("os.environ", GREGALE_AI_FALLBACK_ANALYSIS="true"):
            baseline = summary(data, deploy)
            self.assertNotIn("fallback use by task", baseline)

        def arm(affected):
            return dict(primary_only=dict(passed=95-affected, unreported=0),
                        with_fallback=dict(tasks=affected, passed=affected, unreported=0),
                        unverified=dict(tasks=0, unreported=0), incomplete_settlements=0,
                        backup_millicents=800000, model="private text")

        data["fallback_analysis"] = dict(control=arm(4), candidate=arm(20))
        with patch.dict("os.environ", GREGALE_AI_FALLBACK_ANALYSIS="false", GREGALE_AI_COST_PER_QUALITY_PASS="true"):
            self.assertEqual(summary(data, deploy), baseline)
        with patch.dict("os.environ", GREGALE_AI_FALLBACK_ANALYSIS="true", GREGALE_AI_COST_PER_QUALITY_PASS="false"):
            text = summary(data, deploy)
            self.assertIn("| control | 4 / 100 | 4 / 95 | 91 | 0 | 0 | 0 | $8.00000 |", text)
            self.assertIn("| candidate | 20 / 100 | 20 / 95 | 75 | 0 | 0 | 0 | $8.00000 |", text)
            self.assertIn("Keep control", text)
            self.assertNotIn("private text", text)

    def test_only_aggregates(self):
        deploy = str(uuid4())
        metric = dict(tasks=100, completed=80, completion_percent=80, quality_percent=90,
                      outcome_coverage_percent=100, ai_millicents_per_completion=15000,
                      p95_completion_ms=123, prompt="private text")
        decision = dict(action="keep_control", reasons=["completion_threshold"],
                        estimated_savings_millicents_per_completion=-5000,
                        lower_95_millicents=-9000, upper_95_millicents=-1000)
        data = dict(rollout=dict(config=dict(deployment_id=deploy), revision=42, state="running"),
                    control_fallback_percent=8, candidate_fallback_percent=10,
                    report=dict(control=metric, candidate=metric, recommendation=decision))
        text = summary(data, deploy)
        self.assertIn("$0.15000", text)
        self.assertIn("Keep control", text)
        self.assertIn("completion threshold", text)
        self.assertNotIn("private text", text)
        with self.assertRaises(ValueError):
            summary(data, str(uuid4()))
