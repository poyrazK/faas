"""Offline contract tests for the discovery checks in the Codex client probe."""

import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("client", Path(__file__).with_name("management-mcp-client-acceptance.py"))
client = importlib.util.module_from_spec(spec)
spec.loader.exec_module(client)


class DeferredDiscoveryTest(unittest.TestCase):
    def setUp(self):
        self.names = {"gregale_context", "gregale_find_tools"}
        self.required = {"gregale_context", "gregale_preflight"}
        self.write_tools = {"gregale_apply_deploy"}
        self.calls = []
        self.match = {"name": "gregale_preflight", "listed": True, "read_only": True}
        self.matches = {}

    def request(self, method, params):
        self.assertEqual(method, "mcpServer/tool/call")
        self.assertEqual(params["tool"], "gregale_find_tools")
        self.calls.append(params["arguments"])
        match = self.matches.get(params["arguments"]["query"], self.match)
        return {"structuredContent": {"tools": [match]}}

    def check(self):
        return client.check_tool_inventory(self, "thread", self.names, self.required, self.write_tools)

    def test_exact_discovery_and_preview_only_write_check(self):
        self.assertEqual(self.check(), 1)
        self.assertEqual(self.calls, [
            {"query": "gregale_apply_deploy", "limit": 1, "preview": True},
            {"query": "gregale_preflight", "limit": 1, "preview": False},
        ])

    def test_rejects_write_exposure_and_inexact_or_unavailable_tools(self):
        for change in ({"name": "gregale_apply_deploy"}, {"name": "gregale_other"},
                       {"listed": False}, {"read_only": False}):
            old = self.match
            self.match = {**old, **change}
            with self.assertRaises(RuntimeError):
                self.check()
            self.match = old

    def test_fixture_checks_every_visible_annotation(self):
        tool = {"name": "gregale_context", "annotations": {"readOnlyHint": True}}
        for inventory in ([tool], {tool["name"]: tool}):
            for hint in ({}, {"readOnlyHint": False}):
                tool["annotations"] = hint
                with self.assertRaises(RuntimeError):
                    client.fixture_write_tools(inventory)

    def test_reference_catalog_rejects_listed_and_deferred_writes(self):
        inventory = [{"name": name, "annotations": {"readOnlyHint": True}} for name in self.names]
        self.write_tools = client.fixture_write_tools(inventory)
        self.assertTrue({"gregale_apply_operation", "gregale_apply_env_change", "gregale_apply_route_budgets",
                         "gregale_start_job", "gregale_kill_flag"} <= self.write_tools)
        self.names.add("gregale_apply_operation")
        with self.assertRaises(RuntimeError):
            self.check()
        self.assertEqual(self.calls, [])
        self.names.remove("gregale_apply_operation")
        # A write registration must fail the probe even if it advertises a read hint.
        self.matches["gregale_apply_operation"] = {"name": "gregale_apply_operation", "read_only": True, "listed": False}
        with self.assertRaises(RuntimeError):
            self.check()
        self.assertEqual(self.calls[-1]["query"], "gregale_apply_operation")
        self.assertTrue(all(call["preview"] for call in self.calls))

    def test_domain_check_requires_read_only_in_both_catalogs(self):
        name = "gregale_check_domain"
        self.write_tools = client.fixture_write_tools([])
        self.assertIn(name, self.write_tools)
        self.matches[name] = {"name": name, "read_only": True, "listed": False}
        self.assertEqual(self.check(), 1)
        self.assertTrue(any(call["query"] == name and call["preview"] for call in self.calls))
        self.matches[name]["read_only"] = False
        with self.assertRaises(RuntimeError):
            self.check()

        self.names.remove("gregale_find_tools")
        self.names.update(self.required | {name})
        tool = {"name": name, "annotations": {"readOnlyHint": True}}
        self.write_tools = client.fixture_write_tools([tool])
        self.assertEqual(self.check(), 0)
        tool["annotations"]["readOnlyHint"] = False
        with self.assertRaises(RuntimeError):
            client.fixture_write_tools([tool])

    def test_full_fixture_previews_the_entire_write_catalog(self):
        self.write_tools = client.fixture_write_tools([])
        self.assertEqual(self.check(), 1)
        self.assertEqual([c["query"] for c in self.calls if c["preview"]], sorted(self.write_tools))

    def test_static_catalog_still_requires_all_tools(self):
        self.names.remove("gregale_find_tools")
        with self.assertRaises(RuntimeError):
            self.check()
        self.names.update(self.required)
        self.assertEqual(self.check(), 0)
        self.names.update(self.write_tools)
        with self.assertRaises(RuntimeError):
            self.check()
        self.assertEqual(self.calls, [])


class WorkflowDiscoveryTest(unittest.TestCase):
    def setUp(self):
        self.health = "gregale_get_health"
        self.names = {self.health, "gregale_context", "gregale_search_docs", "gregale_get_docs_page"}
        self.steps = {task: {"action": "select_toolset", "toolset": group} for group, tasks in (
            ("release", ("preflight", "image_review", "source_review")),
            ("diagnose", ("scan_incidents", "capture_incident", "verify_recovery")),
        ) for task in tasks}
        self.steps["scan_incidents"]["fallback"] = self.health
        self.info = {"server_version": "fixture", "toolsets": ["core"],
                     "workflow_tools": {"health": self.health}, "workflow_next": self.steps}
        self.calls = []

    def request(self, method, params):
        self.assertEqual(method, "mcpServer/tool/call")
        tool = params["tool"]
        self.calls.append((tool, params["arguments"]))
        page = "mcp-tools/" + self.health
        return {"structuredContent": {
            "gregale_context": self.info,
            self.health: {"serving_deployment_ids": ["release-base"]},
            "gregale_search_docs": {"results": [{"page": page}]},
            "gregale_get_docs_page": {"markdown": 'serving_deployment_ids "routes"'},
        }[tool]}

    def test_follows_health_only_in_fixture(self):
        for fixture in (False, True):
            self.calls.clear()
            result = client.check_core_reads(self, "thread", self.names, fixture)
            self.assertEqual(self.calls[0], ("gregale_context", {"compact": True}))
            self.assertEqual((self.health, {"app": "alpha"}) in self.calls, fixture)
            self.assertEqual(result["workflow_steps"], 6)

    def test_rejects_unsafe_or_ambiguous_fallback(self):
        for tool in ("gregale_apply_deploy", "gregale_scan_incidents", None):
            self.steps["scan_incidents"]["fallback"] = tool
            with self.assertRaises(RuntimeError):
                client.check_core_reads(self, "thread", self.names, True)
        self.assertEqual({tool for tool, _ in self.calls}, {"gregale_context"})

    def test_rejects_invisible_and_conflicting_tools(self):
        self.info["workflow_tools"]["preflight"] = "gregale_preflight"
        for names in (self.names, self.names | {"gregale_preflight"}):
            with self.assertRaises(RuntimeError):
                client.check_workflow_discovery(self.info, names)

    def test_search_requires_discovery_and_an_unlisted_tool(self):
        self.info["toolsets"].append("release")
        for task in ("preflight", "image_review", "source_review"):
            self.steps.pop(task)
        self.steps["preflight"] = {"action": "find_tool", "query": "gregale_preflight"}
        with self.assertRaises(RuntimeError):
            client.check_workflow_discovery(self.info, self.names)
        self.names.add("gregale_find_tools")
        self.info["workflow_tools"]["find"] = "gregale_find_tools"
        client.check_workflow_discovery(self.info, self.names)
        self.names.add("gregale_preflight")
        with self.assertRaises(RuntimeError):
            client.check_workflow_discovery(self.info, self.names)

    def test_consent_is_independent_of_tool_selection(self):
        self.info["workflow_next"] = {"scan_incidents": {"action": "review_diagnostic_consent", "fallback": self.health}}
        self.info["toolsets"].append("diagnose")
        client.check_workflow_discovery(self.info, self.names | {"gregale_scan_incidents"})

    def test_rejects_reselecting_the_current_catalog(self):
        for selected in (["core", "release"], ["all"], None):
            self.info["toolsets"] = selected
            with self.assertRaises(RuntimeError):
                client.check_workflow_discovery(self.info, self.names)


if __name__ == "__main__":
    unittest.main()
