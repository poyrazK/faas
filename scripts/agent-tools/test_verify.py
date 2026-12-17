from copy import deepcopy
import unittest

from verify import check, INVENTORY, INVOKE, REQUIRED, TYPES


class ReleaseInventory(unittest.TestCase):
    def setUp(self):
        self.origin = "https://api.example.test"
        self.manifest = {
            "name": "gregale",
            "endpoint": self.origin + INVOKE,
            "tools": [{"name": name, "description": "test",
                       "inputSchema": {"type": "object", "required": REQUIRED[name],
                                       "properties": deepcopy(TYPES[name])}}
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
                props = deepcopy(TYPES[name])
                del props["required_artifacts"]
                self.manifest["tools"].append({"name": name, "description": "enqueue",
                    "inputSchema": {"type": "object", "properties": props, "required": REQUIRED[name]}})
                self.assertEqual(check(self.manifest, ["queues"], self.origin)["errors"], [])
                self.assertIn(name + " missing optional required_artifacts",
                              check(self.manifest, None, self.origin)["errors"])
                props["required_artifacts"] = TYPES[name]["required_artifacts"]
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

    def test_every_tool_has_a_contract(self):
        self.assertEqual(set(REQUIRED), {name for group in INVENTORY.values() for name in group})

        self.assertEqual(set(REQUIRED), set(TYPES))

    def use_full_manifest(self):
        self.manifest["tools"] = [
            {"name": name, "description": "test", "inputSchema": {
                "type": "object", "properties": deepcopy(props), "required": REQUIRED[name]}}
            for name, props in TYPES.items()]
        for tool in self.manifest["tools"]:
            if tool["name"] in INVENTORY["storage-artifact-uploads"]:
                schema = tool["inputSchema"]
                schema["additionalProperties"] = False
                props = schema["properties"]
                for field in {"artifact_id", "bucket_id", "approval_id"} & props.keys():
                    props[field]["format"] = "uuid"

    def test_full_manifest_rejects_type_drift(self):
        self.use_full_manifest()
        self.assertTrue(check(self.manifest, None, self.origin)["ready"])
        for name, key, wrong in [
            ("gregale_enqueue", "queue", {"type": "integer"}),
            ("gregale_enqueue", "queue", {"type": "NOT-A-TYPE"}),
            ("gregale_enqueue", "queue", {}),
            ("gregale_enqueue", "payload", {"type": "string"}),
            ("gregale_enqueue_batch", "items", {"type": "array", "items": {"type": "boolean"}}),
            ("gregale_sandbox", "env", {"type": "object", "additionalProperties": {"type": "number"}}),
            ("gregale_ask_human", "fields", {"type": "array", "items": None}),
        ]:
            with self.subTest(tool=name, field=key, value=wrong):
                props = next(t for t in self.manifest["tools"] if t["name"] == name)["inputSchema"]["properties"]
                props[key] = wrong
                report = check(self.manifest, None, self.origin)
                self.assertFalse(report["ready"])
                self.assertEqual(report["advertised"], len(TYPES))
                self.assertTrue(any(name in e and key in e for e in report["errors"]))
                props[key] = TYPES[name][key]

    def test_missing_selectors_or_optional_features(self):
        for name, removed in (
            ("gregale_wait_for_results", ["batch_id", "message_ids"]),
            ("gregale_get_lock", ["resource", "lock_id"]),
            ("gregale_subscribe_event", ["source", "webhook_id"]),
            ("gregale_claim_work", ["wait_seconds"]),
        ):
            with self.subTest(name=name):
                self.use_full_manifest()
                props = next(t for t in self.manifest["tools"] if t["name"] == name)["inputSchema"]["properties"]
                for field in removed:
                    del props[field]
                report = check(self.manifest, None, self.origin)
                self.assertEqual(report["advertised"], len(TYPES))
                self.assertFalse(report["ready"])
                self.assertEqual(report["errors"], [name + " missing input properties " + ", ".join(sorted(removed))])

    def test_missing_or_weakened_arguments(self):
        for name in ("gregale_enqueue", "gregale_enqueue_after", "gregale_enqueue_batch",
                     "gregale_claim_work", "gregale_ask_human", "gregale_run"):
            for field in REQUIRED[name]:
                with self.subTest(name=name, field=field):
                    props = {k: TYPES[name][k] for k in REQUIRED[name]}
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
