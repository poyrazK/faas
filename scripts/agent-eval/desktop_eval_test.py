#!/usr/bin/env python3
"""Unit tests of the desktop agent eval; no desktop or agent runs."""

import json
import sys
import tempfile
import types
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import desktop_eval as de  # noqa: E402


class TasksTest(unittest.TestCase):
    def test_the_task_file_loads_and_covers_each_kind(self):
        tasks = de.load_tasks()
        self.assertEqual({t["kind"] for t in tasks}, {"native app editing", "browser form", "settings navigation", "file round trip",
                                                     "dense browser list", "file manager", "nested menus"})
        for t in tasks:
            for step in t["setup"]:
                if "content_file" in step:
                    self.assertTrue((de.HERE / step["content_file"]).is_file(), step)

    def test_content_files_sit_beside_the_task_file(self):
        with tempfile.TemporaryDirectory() as d:
            (Path(d) / "app.py").write_text("print(1)\n")
            (Path(d) / "tasks.json").write_text(json.dumps([{"id": "x", "kind": "k", "prompt": "p", "budget_usd": 1, "timeout_s": 1,
                                                              "setup": [{"kind": "write", "path": "/tmp/a.py", "content_file": "app.py"}],
                                                              "checks": [{"kind": "file", "path": "/p", "lines": []}]}]))
            tasks = de.load_tasks(Path(d) / "tasks.json")
            self.assertEqual(Path(tasks[0]["setup"][0]["content_file"]).read_text(), "print(1)\n")
        for t in de.load_tasks(de.HERE / "desktop_tasks_hard.json"):
            for step in t["setup"]:
                if "content_file" in step:
                    self.assertTrue(Path(step["content_file"]).is_file(), step)

    def test_a_bad_task_is_refused(self):
        with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
            json.dump([{"id": "x", "kind": "k", "prompt": "p", "setup": [{"kind": "curl"}], "checks": [], "budget_usd": 1, "timeout_s": 1}], f)
        with self.assertRaises(de.EvalError):
            de.load_tasks(Path(f.name))


class ChecksTest(unittest.TestCase):
    def test_file_lines_ignore_the_final_newline_and_trailing_spaces(self):
        check = {"path": "/p", "lines": ["a", "b"]}
        self.assertTrue(de.check_file("a \nb\n", check)[0])
        self.assertFalse(de.check_file("a\nb\nc\n", check)[0])
        self.assertFalse(de.check_file(None, check)[0])

    def test_jsonl_last_reads_only_the_last_submission(self):
        check = {"path": "/s", "fields": {"plan": "team"}, "absent": ["newsletter"]}
        self.assertTrue(de.check_jsonl_last('{"plan":"starter"}\n{"plan":"team"}\n', check)[0])
        self.assertFalse(de.check_jsonl_last('{"plan":"team","newsletter":"on"}\n', check)[0])
        self.assertFalse(de.check_jsonl_last("", check)[0])

    def test_file_line_ending_crlf(self):
        check = {"path": "/p", "lines": ["a", "b"], "line_ending": "crlf"}
        self.assertTrue(de.check_file("a\r\nb\r\n", check)[0])
        self.assertFalse(de.check_file("a\nb\n", check)[0])

    def test_jsonl_last_keys_is_the_exact_set(self):
        check = {"path": "/s", "keys": ["a", "b"]}
        self.assertTrue(de.check_jsonl_last('{"b":"on","a":"on"}\n', check)[0])
        self.assertFalse(de.check_jsonl_last('{"a":"on","b":"on","c":"on"}\n', check)[0])
        self.assertFalse(de.check_jsonl_last('{"a":"on"}\n', check)[0])

    def test_paths(self):
        check = {"exist": ["/n"], "absent": ["/o"]}
        self.assertTrue(de.check_paths({"/n": True, "/o": False}, check)[0])
        self.assertFalse(de.check_paths({"/n": True, "/o": True}, check)[0])
        self.assertFalse(de.check_paths({"/n": False, "/o": False}, check)[0])

    def test_xfconf_compares_the_value(self):
        check = {"channel": "c", "property": "/p", "equals": "5000"}
        self.assertTrue(de.check_xfconf("5000\n", check)[0])
        self.assertFalse(de.check_xfconf("1000\n", check)[0])
        self.assertFalse(de.check_xfconf(None, check)[0])


class ToolUseTest(unittest.TestCase):
    def test_counts_tree_reads_and_action_kinds(self):
        metrics = {"tool_calls": {de.TOOLS[0]: 2, de.TOOLS[1]: 3, "Bash": 1},
                   "tool_inputs": [json.dumps(x) for x in (
                       {"sandbox_id": "s", "tree": True}, {"sandbox_id": "s"},
                       {"sandbox_id": "s", "action": "element", "ref": 3, "element_action": "click"},
                       {"sandbox_id": "s", "action": "click", "x": 1, "y": 2},
                       {"sandbox_id": "s", "action": "type", "text": "hi"}, {"command": "ls"})]}
        use = de.tool_use(metrics)
        self.assertEqual(use, {"screenshots": 2, "tree_reads": 1, "actions": 3, "element_actions": 1, "pixel_actions": 1, "step_calls": 0,
                               "text_finds": 0, "text_clicks": 0, "other_tools": 1})

    def test_counts_text_finds_and_clicks_by_text(self):
        metrics = {"tool_calls": {de.TOOLS[0]: 1, de.TOOLS[1]: 1},
                   "tool_inputs": [json.dumps(x) for x in (
                       {"sandbox_id": "s", "find_text": "Save"},
                       {"sandbox_id": "s", "action": "steps", "steps": [
                           {"action": "click", "text": "Save"}, {"action": "click", "x": 1, "y": 2}]})]}
        use = de.tool_use(metrics)
        self.assertEqual((use["screenshots"], use["text_finds"], use["text_clicks"], use["pixel_actions"]), (1, 1, 1, 1))

    def test_action_steps_count_each_step(self):
        metrics = {"tool_calls": {de.TOOLS[1]: 1},
                   "tool_inputs": [json.dumps({"sandbox_id": "s", "action": "steps", "steps": [
                       {"action": "click", "x": 1, "y": 2}, {"action": "type", "text": "a"},
                       {"action": "element", "ref": 2, "element_action": "press"}]})]}
        use = de.tool_use(metrics)
        self.assertEqual((use["actions"], use["pixel_actions"], use["element_actions"], use["step_calls"]), (3, 1, 1, 1))

    def test_tree_always_variant_counts_the_default_tree_and_triple_clicks(self):
        metrics = {"tool_calls": {de.TOOLS[0]: 2, de.TOOLS[1]: 3},
                   "tool_inputs": [json.dumps(x) for x in (
                       {"sandbox_id": "s"}, {"sandbox_id": "s", "tree": False},
                       {"sandbox_id": "s", "action": "triple_click", "x": 1, "y": 2},
                       {"sandbox_id": "s", "action": "key", "keys": ["Return"], "tree": False},
                       {"sandbox_id": "s", "action": "type", "text": "hi", "screenshot": False})]}
        use = de.tool_use(metrics, "tree-always")
        self.assertEqual((use["screenshots"], use["tree_reads"], use["actions"], use["pixel_actions"]), (2, 2, 3, 1))
        # The product's tree variant counts only the trees asked for.
        self.assertEqual(de.tool_use(metrics, "tree")["tree_reads"], 0)

    def test_tree_variant_counts_an_act_tree_and_a_tree_scope(self):
        metrics = {"tool_calls": {de.TOOLS[0]: 1, de.TOOLS[1]: 1},
                   "tool_inputs": [json.dumps(x) for x in (
                       {"sandbox_id": "s", "tree_scope": "all"},
                       {"sandbox_id": "s", "action": "click", "x": 1, "y": 2, "tree": True})]}
        self.assertEqual(de.tool_use(metrics, "tree")["tree_reads"], 2)


class JsonlCountTest(unittest.TestCase):
    def test_count_refuses_extra_submissions(self):
        check = {"path": "/p", "count": 1, "fields": {"id": "a"}}
        self.assertTrue(de.check_jsonl_last('{"id": "a"}\n', check)[0])
        ok, why = de.check_jsonl_last('{"id": "b"}\n{"id": "a"}\n', check)
        self.assertFalse(ok)
        self.assertIn("2 submissions, want 1", why)


class CommandTest(unittest.TestCase):
    def test_ssh_quotes_the_remote_docker_command(self):
        argv = de.Docker("u@h", "k.pem", sudo=True).argv(["exec", "c", "sh", "-c", "echo 'x y'"])
        self.assertEqual(argv[0], "ssh")
        self.assertIn("-i", argv)
        self.assertEqual(argv[-1], "sudo -n docker exec c sh -c 'echo '\"'\"'x y'\"'\"''")

    def test_claude_gets_only_the_desktop_tools_and_the_variant(self):
        with tempfile.TemporaryDirectory() as d:
            cmd = de.claude_command("p", Path(d), "/bin/mcp", de.Docker("u@h", "", True), "gde-1", "pixels", 2.0, None)
            config = json.loads((Path(d) / "mcp.json").read_text())
        allowed = cmd[cmd.index("--allowedTools") + 1:cmd.index("--strict-mcp-config")]
        self.assertEqual(tuple(allowed), de.TOOLS)
        self.assertEqual(config["mcpServers"]["desktop"]["args"], ["-sandbox", "gde-1", "-pixels", "-ssh", "u@h", "-sudo"])
        with tempfile.TemporaryDirectory() as d:
            de.claude_command("p", Path(d), "/bin/mcp", de.Docker(), "gde-1", "tree-always", 2.0, None)
            config = json.loads((Path(d) / "mcp.json").read_text())
        self.assertEqual(config["mcpServers"]["desktop"]["args"], ["-sandbox", "gde-1", "-tree-always"])
        with tempfile.TemporaryDirectory() as d:
            de.claude_command("p", Path(d), "/bin/mcp", de.Docker(), "gde-1", "no-text", 2.0, None)
            config = json.loads((Path(d) / "mcp.json").read_text())
        self.assertEqual(config["mcpServers"]["desktop"]["args"], ["-sandbox", "gde-1", "-no-text"])
        with tempfile.TemporaryDirectory() as d:
            de.claude_command("p", Path(d), "/bin/mcp", de.Docker(), "gde-1", "no-choose-file", 2.0, None)
            config = json.loads((Path(d) / "mcp.json").read_text())
        self.assertEqual(config["mcpServers"]["desktop"]["args"], ["-sandbox", "gde-1", "-no-choose-file"])

    def test_typed_credentials_go_to_the_server_in_a_private_file(self):
        typed = [{"name": "crm-password", "value": "fixture-value", "sites": ["127.0.0.1"]}]
        with tempfile.TemporaryDirectory() as d:
            cmd = de.claude_command("p", Path(d), "/bin/mcp", de.Docker(), "gde-1", "tree", 2.0, None, typed)
            config = json.loads((Path(d) / "mcp.json").read_text())
            path = Path(d) / "typed-credentials.json"
            self.assertEqual(config["mcpServers"]["desktop"]["args"], ["-sandbox", "gde-1", "-typed-credentials", str(path)])
            self.assertEqual(json.loads(path.read_text()), typed)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertNotIn("fixture-value", " ".join(cmd))


class HostedTest(unittest.TestCase):
    def test_hosted_runs_the_bridge_shim_with_only_gregale_desktop(self):
        with tempfile.TemporaryDirectory() as d:
            cmd = de.claude_command("p", Path(d), "http://127.0.0.1:18790", de.Docker(), "sbx-1", "hosted", 2.0, None)
            config = json.loads((Path(d) / "mcp.json").read_text())
        allowed = cmd[cmd.index("--allowedTools") + 1:cmd.index("--strict-mcp-config")]
        self.assertEqual(tuple(allowed), de.HOSTED_TOOLS)
        args = config["mcpServers"]["desktop"]["args"]
        self.assertTrue(args[0].endswith("desktop_bridge_mcp.py"))
        self.assertEqual(args[1:], ["--bridge", "http://127.0.0.1:18790"])

    def test_hosted_tool_use_counts_screenshots_and_trees(self):
        metrics = {"tool_calls": {de.HOSTED_TOOLS[0]: 4},
                   "tool_inputs": [json.dumps(x) for x in (
                       {"action": "screenshot", "session_id": "s"}, {"action": "tree", "session_id": "s"},
                       {"action": "element", "ref": 2, "element_action": "press", "session_id": "s"},
                       {"action": "triple_click", "x": 1, "y": 2, "session_id": "s"})]}
        use = de.tool_use(metrics)
        self.assertEqual((use["screenshots"], use["tree_reads"], use["actions"], use["element_actions"], use["other_tools"]), (1, 1, 2, 1, 0))


class RunOneTest(unittest.TestCase):
    def test_an_unexpected_error_is_one_failed_run(self):
        task = {"id": "t", "kind": "app", "setup": [], "prompt": "p", "budget_usd": 1.0, "timeout_s": 10, "checks": []}
        options = types.SimpleNamespace(keep=True, bridge="", image="i", mcp_binary="m", model=None)
        real = de.start_desktop
        de.start_desktop = lambda *a: (_ for _ in ()).throw(ValueError("bad line"))
        try:
            record = de.run_one(task, "tree", de.Docker(), options)
        finally:
            de.start_desktop = real
        self.assertFalse(record["success"])
        self.assertIn("ValueError: bad line", record["error"])


class SummaryTest(unittest.TestCase):
    def test_summary_has_a_row_per_run_and_per_variant(self):
        records = [{"task": "t", "variant": "tree", "success": True, "turns": 4, "cost_usd": 0.5, "agent_s": 30, "tools": {}},
                   {"task": "t", "variant": "pixels", "success": False, "turns": 9, "cost_usd": 1.0, "agent_s": 60, "tools": {}}]
        text = de.summary(records)
        self.assertIn("| tree | 1/1 |", text)
        self.assertIn("| pixels | 0/1 |", text)


if __name__ == "__main__":
    unittest.main()
