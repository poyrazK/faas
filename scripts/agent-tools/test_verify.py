import unittest

from verify import check, INVENTORY, INVOKE


class ReleaseInventory(unittest.TestCase):
    def setUp(self):
        self.origin = "https://api.example.test"
        self.manifest = {
            "name": "gregale",
            "endpoint": self.origin + INVOKE,
            "tools": [{"name": name, "description": "test",
                       "inputSchema": {"type": "object", "properties": {}}}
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
                "result_schema": {}, "required_artifacts": {"type": "array"}},
                "required": ["result_schema"]}})
        report = check(self.manifest, None, self.origin)
        self.assertIn("gregale_enqueue missing optional result_schema", report["errors"])

    def test_enqueue_contract_matches_publication_profile(self):
        for name in ("gregale_enqueue", "gregale_enqueue_batch", "gregale_enqueue_after"):
            with self.subTest(tool=name):
                props = {"result_schema": {}}
                self.manifest["tools"].append({"name": name, "description": "enqueue",
                    "inputSchema": {"type": "object", "properties": props}})
                self.assertEqual(check(self.manifest, ["queues"], self.origin)["errors"], [])
                self.assertIn(name + " missing optional required_artifacts",
                              check(self.manifest, None, self.origin)["errors"])
                props["required_artifacts"] = {"type": "array"}
                self.assertEqual(check(self.manifest, None, self.origin)["errors"], [])
                self.assertIn(name + " advertises required_artifacts without publication support",
                              check(self.manifest, ["queues"], self.origin)["errors"])
                self.manifest["tools"].pop()

    def test_artifact_upload_contract(self):
        for name in INVENTORY["storage-artifact-uploads"]:
            with self.subTest(tool=name):
                fields = ["bucket_id", "key", "artifact_id"]
                optional = ["app"]
                if name == "gregale_request_artifact_upload":
                    fields.append("review_id")
                    optional.append("approval_id")
                props = {k: {"type": "string"} for k in fields + optional}
                for k in ("artifact_id", "bucket_id", "approval_id"):
                    if k in props:
                        props[k]["format"] = "uuid"
                schema = {"type": "object", "properties": props, "required": fields,
                          "additionalProperties": False}
                self.manifest["tools"].append({"name": name, "description": "upload", "inputSchema": schema})
                self.assertEqual(check(self.manifest, None, self.origin)["errors"], [])
                props["url"] = {"type": "string"}
                self.assertTrue(check(self.manifest, None, self.origin)["errors"])
                del props["url"]
                fields.pop()
                self.assertTrue(check(self.manifest, None, self.origin)["errors"])
                self.manifest["tools"].pop()

    def test_invalid_response(self):
        for manifest in (None, [], {}, {"name": "gregale", "tools": [None]}):
            with self.assertRaises(ValueError):
                check(manifest, None, self.origin)
