import unittest

from verify import check, INVENTORY, INVOKE, REQUIRED


class ReleaseInventory(unittest.TestCase):
    def setUp(self):
        self.origin = "https://api.example.test"
        self.manifest = {
            "name": "gregale",
            "endpoint": self.origin + INVOKE,
            "tools": [{"name": name, "description": "test",
                       "inputSchema": {"type": "object", "required": REQUIRED[name],
                                       "properties": {k: {} for k in REQUIRED[name]}}}
                      for name in INVENTORY["core"]],
        }

    def test_minimal_host_requires_explicit_profile(self):
        self.assertTrue(check(self.manifest, ["core"], self.origin)["ready"])
        full = check(self.manifest, None, self.origin)
        self.assertFalse(full["ready"])
        self.assertIn("gregale_get_work_contract", full["missing"])

    def test_same_count_wrong_tools(self):
        self.manifest["tools"][0] = self.manifest["tools"][1]
        report = check(self.manifest, ["core"], self.origin)
        self.assertFalse(report["ready"])
        self.assertEqual(report["missing"], ["gregale_sleep"])
        self.assertEqual(report["duplicate"], ["gregale_run"])

    def test_wrong_target_and_unexpected_tools(self):
        self.manifest["tools"].append({"name": "other"})
        report = check(self.manifest, ["core"], "https://other.example.test")
        self.assertFalse(report["ready"])
        self.assertTrue(report["errors"])
        self.assertEqual(report["unexpected"], ["other"])

    def test_enqueue_compatibility(self):
        self.manifest["tools"].append({"name": "gregale_enqueue", "description": "enqueue",
            "inputSchema": {"type": "object", "properties": {
                "queue": {}, "payload": {}, "result_schema": {}, "required_artifacts": {"type": "array"}},
                "required": ["queue", "payload", "result_schema"]}})
        report = check(self.manifest, None, self.origin)
        self.assertIn("gregale_enqueue missing optional result_schema", report["errors"])

    def test_enqueue_contract_matches_publication_profile(self):
        for name in ("gregale_enqueue", "gregale_enqueue_batch", "gregale_enqueue_after"):
            with self.subTest(tool=name):
                props = {"result_schema": {}, **{k: {} for k in REQUIRED[name]}}
                self.manifest["tools"].append({"name": name, "description": "enqueue",
                    "inputSchema": {"type": "object", "properties": props, "required": REQUIRED[name]}})
                self.assertEqual(check(self.manifest, ["queues"], self.origin)["errors"], [])
                self.assertIn(name + " missing optional required_artifacts",
                              check(self.manifest, None, self.origin)["errors"])
                props["required_artifacts"] = {"type": "array"}
                self.assertEqual(check(self.manifest, None, self.origin)["errors"], [])
                self.assertIn(name + " advertises required_artifacts without publication support",
                              check(self.manifest, ["queues"], self.origin)["errors"])
                self.manifest["tools"].pop()

    def test_every_tool_has_a_contract(self):
        self.assertEqual(set(REQUIRED), {name for group in INVENTORY.values() for name in group})

    def test_missing_or_weakened_arguments(self):
        for name in ("gregale_enqueue", "gregale_enqueue_after", "gregale_enqueue_batch",
                     "gregale_claim_work", "gregale_ask_human", "gregale_run"):
            for field in REQUIRED[name]:
                with self.subTest(name=name, field=field):
                    props = {k: {} for k in REQUIRED[name]}
                    props["result_schema"] = {}
                    schema = {"type": "object", "properties": props,
                              "required": [k for k in REQUIRED[name] if k != field]}
                    self.manifest["tools"].append({"name": name, "description": "test", "inputSchema": schema})
                    for _ in range(2):
                        errors = check(self.manifest, ["queues"], self.origin)["errors"]
                        self.assertTrue(any(e.startswith(name + " ") for e in errors))
                        props.pop(field, None)
                    self.manifest["tools"].pop()

    def test_invalid_response(self):
        for manifest in (None, [], {}, {"name": "gregale", "tools": [None]}):
            with self.assertRaises(ValueError):
                check(manifest, None, self.origin)
