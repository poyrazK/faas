#!/usr/bin/env python3
import json
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from deployment_prime_timings import report


def trace(key="private"):
    def change(status):
        return {"msg": "deployment_changed", "payload": json.dumps({
            "status": status, "kind": "image", "app_id": "private-app", "deployment_id": key})}

    rows = [
        change("pending"),
        {"msg": "imaged: image preparation timing", "deployment": key, "total_ms": 800},
        {"msg": "vmm: cold boot readiness", "instance": key + "-vm", "pre_ready_ms": 65,
         "wait_ready_ms": 0, "deployment": key, "wake_id": key + "-wake"},
        {"msg": "wake ok", "instance": key + "-vm", "method": "cold_boot", "wake_id": key + "-wake",
         "total_ms": 1800, "cold_boot_ms": 1500},
        {"msg": "sched: primed init snapshot", "instance": key + "-vm", "deployment": key},
        {"msg": "park: capture timing", "instance": key + "-vm", "err": None,
         "last_phase": "publish", "total_ms": 950},
        change("live"),
    ]
    for index, row in enumerate(rows):
        row["time"] = f"2026-12-10T12:00:0{index}Z"
    return rows


class DeploymentPrimeTimingsTest(unittest.TestCase):
    def test_join_out_of_order_and_deduplicate_without_exposing_payloads(self):
        rows = trace()
        older = trace("older")
        del older[2]
        result = report(rows + older + list(reversed(rows)) + [
            {"msg": "deployment_changed", "payload": "not-json"},
            {"msg": "events: emit", "kind": "wake.readiness_200", "subject": None},
        ])
        self.assertEqual((result["complete"], result["excluded"]), (2, 0))
        timings = result["intervals_ms"]
        self.assertEqual(timings["pending_to_live_ms"]["p50"], 6000)
        self.assertEqual(timings["after_capture_to_live_ms"]["p95"], 1000)
        self.assertEqual(timings["wait_ready_ms"], {"n": 1, "p50": 0, "p95": 0})
        self.assertEqual(timings["pre_ready_ms"]["p50"], 65)
        self.assertNotIn("private", json.dumps(result))

    def test_fast_capture_and_non_http_guest_do_not_require_slow_park_or_http_logs(self):
        rows = trace()
        del rows[4:6]
        summary = report(rows)
        self.assertEqual(summary["complete"], 1)
        self.assertEqual(summary["intervals_ms"]["wait_ready_ms"]["n"], 1)
        self.assertNotIn("snapshot_capture_ms", summary["intervals_ms"])
        rows[2]["wake_id"] = "other"
        self.assertNotIn("cold_boot_ms", report(rows)["intervals_ms"])

    def test_omit_only_the_ambiguous_or_unmeasured_stages(self):
        for index, update, missing in [(3, {"method": "restore"}, "cold_boot_ms"),
                                       (3, {"total_ms": True}, "initial_wake_ms"),
                                       (5, {"err": "private"}, "snapshot_capture_ms"),
                                       (5, {"instance": "other-vm"}, "snapshot_capture_ms"),
                                       (1, {"total_ms": -1}, "image_preparation_ms")]:
            with self.subTest(update=update):
                rows = trace()
                rows[index].update(update)
                self.assertNotIn(missing, report(rows)["intervals_ms"])
        rows = trace()
        self.assertNotIn("cold_boot_ms", report(rows + [{**rows[3], "total_ms": 1801}])["intervals_ms"])
        other = trace("other")
        other[4]["instance"] = rows[4]["instance"]
        self.assertNotIn("cold_boot_ms", report(rows + other)["intervals_ms"])

    def test_require_complete_ordered_pending_and_live_pair(self):
        rows = trace()
        self.assertEqual(report(rows[:-1])["excluded"], 1)
        rows[-1]["time"] = "2026-12-10T11:56:00Z"
        self.assertEqual(report(rows), {"complete": 0, "excluded": 1, "intervals_ms": {}})


if __name__ == "__main__":
    unittest.main()
