import json
import unittest

from deployment_timings import report


class DeploymentTimingsTest(unittest.TestCase):
    def test_deduplicate_and_group_only_measured_intervals(self):
        first = {"app_id": "app-one", "id": "first", "build_cache_status": "hit",
                 "timings": {"time_to_ready_ms": 20, "build_queue_ms": 0,
                             "build_execution_ms": -1, "extra": "sensitive"}}
        second = {"app_id": "app-one", "id": "second", "build_cache_status": "miss",
                  "timings": {"time_to_ready_ms": 100, "build_queue_ms": False}}
        result = report([first, {"deployment": first, "previous": second},
                         {"app_id": "app-one", "id": "first", "status": "pending"},
                         second, {"app_id": "app-one", "id": "third", "status": "failed"},
                         {"app_id": "app-one", "id": "fourth", "status": "cancelled"},
                         {"app_id": "app-one", "id": "fifth", "status": "live"}])
        self.assertEqual(result["outcomes"], {"ready": 2, "failed": 1, "cancelled": 1, "other_or_incomplete": 1})
        self.assertEqual(result["ready_intervals_ms"], {
            "time_to_ready_ms": {"n": 2, "p50": 60, "p95": 100},
            "build_queue_ms": {"n": 1, "p50": 0, "p95": 0},
        })
        self.assertEqual(result["by_build_cache"]["hit"]["time_to_ready_ms"]["n"], 1)
        self.assertNotIn("app-one", json.dumps(result))
        self.assertNotIn("sensitive", json.dumps(result))

    def test_legacy_receipt_and_repeated_stages(self):
        stages = {"history": [
            {"name": "image_build", "status": "completed", "duration_ms": 20},
            {"name": "image_build", "status": "completed", "duration_ms": 40},
            {"name": "readiness", "status": "failed", "ended_at": "2026-12-01T01:00:00.100Z"},
            {"name": "readiness", "status": "completed", "ended_at": "2026-12-01T01:00:01Z", "duration_ms": 1},
        ], "hosting_verification": {"started_at": "2026-12-01T01:00:00.400Z", "completed_at": "2026-12-01T01:00:00.900Z"}}
        result = report([{"app_id": "app", "id": "record", "created_at": "2026-12-01T04:00:00+03:00",
                          "stage_state": json.dumps(stages), "build_cache_status": "private"}])
        values = result["by_build_cache"]["unknown"]
        self.assertEqual(values["time_to_ready_ms"]["p50"], 1000)
        self.assertEqual(values["stage_image_build_ms"]["p50"], 60)
        self.assertEqual(values["hosting_verification_ms"]["p50"], 500)
        self.assertNotIn("private", json.dumps(result))

    def test_no_assumed_success(self):
        with self.assertRaises(ValueError):
            report([{"message": "not a deployment"}])
        row = {"app_id": "app", "id": "record", "created_at": "2026-12-01T01:00:00Z",
               "stage_state": {"history": [{"name": "readiness", "status": "completed",
                                            "ended_at": "2026-12-01T00:00:00Z"}]}}
        self.assertEqual(report([row])["ready_intervals_ms"], {})


if __name__ == "__main__":
    unittest.main()
