#!/usr/bin/env python3
import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from deployment_prime_timings import records, report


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
    def test_runtime_base_parallel_time_is_separate_from_remaining_wait(self):
        rows = []
        for index, extra in enumerate((
                {"runtime_base_parallel": True, "runtime_base_stage_ms": 640},
                {"runtime_base_parallel": False, "runtime_base_ms": 400},
                {}, {"runtime_base_parallel": "false"},
                {"runtime_base_parallel": True, "runtime_base_stage_ms": 801},
                {"runtime_base_parallel": False, "resumed_at": "layer_published"})):
            sample = trace(f"private-{index}")
            sample[1].update({"resumed_at": "preparing", "layer_ms": 390, "runtime_base_ms": 270, **extra})
            rows.extend(sample)
        result = report(rows)
        self.assertEqual(result["intervals_ms"]["image_layer_ms"]["n"], 5)
        groups = result["by_base_preparation"]
        self.assertEqual(set(groups), {"parallel", "serial"})
        self.assertEqual(groups["parallel"]["image_runtime_base_stage_ms"]["p50"], 640)
        self.assertEqual(groups["parallel"]["image_runtime_base_ms"], {"n": 1, "p50": 270, "p95": 270})
        self.assertEqual(groups["parallel"]["image_preparation_ms"]["p50"], 800)
        self.assertEqual(groups["serial"]["image_runtime_base_ms"]["n"], 1)
        self.assertNotIn("image_runtime_base_stage_ms", groups["serial"])
        self.assertNotIn("private", json.dumps(result))

    def test_mixed_daemon_formats_and_duplicate_captures(self):
        rows = trace()
        del rows[4:6]  # no HTTP burst or slow park warning
        del rows[2]
        prefix = "   2026/12/10 12:00:02 INFO vmm: "
        ready = prefix + ("cold boot readiness instance=private-vm deployment=private "
                          "wake_id=private-wake pre_ready_ms=16 wait_ready_ms=30")
        capture = prefix + ("snapshot capture timing instance=private-vm "
                            "key=snap/private/captures/id/v2/mem create_ms=23 publish_drive_ms=0 total_ms=50 "
                            "create_mode=sparse_init mem_bytes=1048576 create_allocated_bytes=4096")
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp) / "run.log"
            log.write_text("\n".join([*(json.dumps(row) for row in rows), ready, capture, capture, "PASS"]))
            result = report(records([log]))
        timings = result["intervals_ms"]
        self.assertEqual(timings["snapshot_create_ms"], {"n": 1, "p50": 23, "p95": 23})
        self.assertEqual(timings["snapshot_publish_drive_ms"]["p50"], 0)
        self.assertEqual(timings["wait_ready_ms"]["p50"], 30)
        self.assertNotIn("mem_bytes", timings)
        sparse = result["by_create_mode"]["sparse_init"]
        self.assertEqual(sparse["create_allocated_bytes"], {"n": 1, "p50": 4096, "p95": 4096})
        self.assertEqual(sparse["pending_to_live_ms"]["p50"], 6000)
        self.assertNotIn("private", json.dumps(result))

    def test_creation_modes_keep_retries_separate_and_omit_unmeasured_bytes(self):
        rows = []
        for index, mode in enumerate(("full", "full_retry", "sparse_init", "private-text", None)):
            key = "private-" + str(index)
            rows.extend(trace(key))
            rows.append({"msg": "vmm: snapshot capture timing", "instance": key + "-vm",
                         "key": f"snap/{key}/captures/id/v2/mem", "create_mode": mode,
                         "create_ms": 10 + index, "total_ms": 20, "mem_bytes": True,
                         "create_allocated_bytes": -1})
        result = report(rows)
        self.assertEqual(result["intervals_ms"]["snapshot_create_ms"]["n"], 5)
        groups = result["by_create_mode"]
        self.assertEqual(set(groups), {"full", "full_retry", "sparse_init"})
        self.assertEqual(groups["full_retry"]["snapshot_create_ms"]["p50"], 11)
        self.assertNotIn("create_allocated_bytes", groups["full_retry"])
        self.assertNotIn("mem_bytes", groups["full"])
        self.assertNotIn("private", json.dumps(result))
        self.assertNotIn("by_create_mode", report(trace()))

    def test_only_credit_init_phases_within_a_successful_park(self):
        event = {"msg": "vmm: snapshot capture timing", "instance": "private-vm",
                 "key": "snap/private/captures/id/v2/mem", "total_ms": 30, "create_ms": 25,
                 "create_mode": "sparse_init", "time": "2026-12-10T12:00:04.500Z"}
        for with_park in (True, False):
            rows = trace()
            if not with_park:
                del rows[5]  # fast successful parks have no outer timing
            result = report(rows + [event])
            self.assertEqual(result["by_create_mode"]["sparse_init"]["snapshot_create_ms"]["n"], 1)
            for stamp in ("2026-12-10T12:00:02Z", "2026-12-11T12:00:00Z", "bad", None):
                self.assert_uncredited(rows + [{**event, "time": stamp}])
        self.assert_uncredited(trace() + [{**event, "time": "2026-12-10T12:00:05.900Z"}])
        for extra in ({"err": "publish failed"}, {"last_phase": "freeze"}):
            rows = trace()
            rows[5].update(extra)
            self.assert_uncredited(rows + [event])
        self.assert_uncredited(trace() + [{**trace()[5], "err": "conflicting park"}, event])

    def assert_uncredited(self, rows):
        summary = report(rows)
        self.assertNotIn("by_create_mode", summary)
        self.assertNotIn("snapshot_create_ms", summary["intervals_ms"])
        self.assertEqual(summary["intervals_ms"]["pending_to_live_ms"]["n"], 1)

    def test_only_use_unambiguous_matching_init_capture_phases(self):
        event = {"msg": "vmm: snapshot capture timing", "instance": "private-vm",
                 "key": "snap/private/captures/id/v2/mem", "total_ms": 30, "publish_mem_drive_ms": 25}
        fields = report(trace() + [event])["intervals_ms"]
        self.assertEqual(fields["snapshot_publish_mem_drive_ms"]["p50"], 25)
        self.assertNotIn("snapshot_publish_drive_ms", fields)
        for change in ({"key": "snap/other/captures/id/v2/mem"},
                       {"key": "snap/private/warm/captures/id/v2/mem"},
                       {"publish_mem_drive_ms": True}, {"total_ms": 20}):
            for rows in ([{**event, **change}], [event, {**event, **change}]):
                self.assertNotIn("snapshot_publish_mem_drive_ms", report(trace() + rows)["intervals_ms"])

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
