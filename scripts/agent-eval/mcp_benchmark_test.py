#!/usr/bin/env python3
"""Local contract tests. No agent invocation or paid calls."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock

import mcp_benchmark as bench
import mcp_response_gate as gate


TRACE = ["gregale_preflight", "gregale_plan_deploy"]
FINISH = "gregale_eval_finish"


def events(agent, tools, extra=(), *, tool_error=None):
    codes = {"gregale_plan_deploy": "preflight_changed", "gregale_apply_rollback": "capacity_unavailable",
             "gregale_apply_env_change": "transport_error", "gregale_apply_deploy": "plan_stale",
             "gregale_get_log_drain_health": "log_drain_changed"}
    error_text = json.dumps({"code": codes.get(tool_error, "hidden"), "message": "hidden"})
    if agent == "codex":
        lines = []
        for name in tools:
            failed = name == tool_error
            result = {"content": [{"type": "text", "text": error_text if failed else "hidden"}], "isError": failed}
            item = {"type": "mcp_tool_call", "server": "gregale", "tool": name,
                    "status": "failed" if failed else "completed", "result": result}
            lines.append({"type": "item.completed", "item": item})
        lines.extend(extra)
        lines.append({"type": "turn.completed", "usage": {"input_tokens": 23, "output_tokens": 4}})
    else:
        blocks = [{"type": "tool_use", "id": f"call-{i}", "name": "mcp__gregale__" + name, "input": {"secret": "hidden"}}
                  for i, name in enumerate(tools)]
        replies = []
        for block in reversed(blocks):
            failed = block["name"] == f"mcp__gregale__{tool_error}"
            replies.append({"type": "tool_result", "tool_use_id": block["id"],
                            "content": error_text if failed else "hidden", "is_error": failed})
        lines = [{"type": "assistant", "message": {"content": list(extra) + blocks}},
                 {"type": "user", "message": {"content": replies}},
                 {"type": "result", "subtype": "success", "result": "hidden", "total_cost_usd": 0.05}]
    return "\n".join(map(json.dumps, lines))


class BenchmarkTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.path = self.root / "report.json"
        self.grade = {"scenario": "review", "passed": True, "outcome": "reviewed", "native_writes": 0,
                      "expected_native_writes": 0, "tools": TRACE, "tool_calls": 2, "catalog_reads": 1,
                      "tool_call_budget": 2, "private": "hidden"}
        self.card = {"mode": "stdio", "total": 1, "passed": 1, "runs": [self.grade]}
        self.save()

    def save(self):
        self.path.write_text(json.dumps(self.card))

    def score(self, agent="codex", calls=(*TRACE, FINISH), extra=()):
        return bench.evaluate(agent, "review", 0, events(agent, calls, extra), "", self.path)

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_response_suite_grades_real_event_formats(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowResponse\nTestAgentWorkflowResponseCurrent\nv1.2.3")
        def client(cmd, work, timeout):
            if cmd[0] == "codex":
                args = json.loads(next(arg for arg in cmd if arg.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            else:
                args = json.loads(cmd[cmd.index("--mcp-config") + 1])["mcpServers"]["gregale"]["args"]
            case = args[1].split("=", 1)[1]
            trace = gate.expected_tools(case)
            self.grade.update(scenario=case, tools=trace, outcome=gate.OUTCOMES[case],
                              tool_calls=len(trace), tool_call_budget=len(trace), submitted_outcome=gate.OUTCOMES[case],
                              catalog_bytes=30000, reply_bytes=12345, compact_replies=1)
            if case in gate.CURRENT:
                self.grade["capture_fresh_seconds"] = 48
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            lines = events(cmd[0], [*trace, FINISH]).splitlines()
            if cmd[0] == "claude":
                result = json.loads(lines[-1])
                result["modelUsage"] = {"sample": {"inputTokens": 31, "cacheReadInputTokens": 22,
                                                    "cacheCreationInputTokens": 8, "outputTokens": 6}}
                lines[-1] = json.dumps(result)
            return 0, "\n".join(lines), ""

        execute.side_effect = client
        dest = self.root / "matrix.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--response", "--compact"])
        card = json.loads(dest.read_text())
        self.assertEqual(rc, 0)
        self.assertEqual(card["response_gate"]["by_agent"], {"codex": 8, "claude": 8})
        self.assertEqual(card["summary"]["codex"]["response"]["correct_tool_sequence"], 8)
        self.assertEqual(card["runs"][0]["grade"]["submitted_outcome"], "review_memory")
        self.assertNotIn("hidden", dest.read_text())
        with mock.patch("builtins.print"):
            self.assertEqual(gate.main([str(dest)]), 0)
            card["runs"].pop()
            dest.write_text(json.dumps(card))
            self.assertEqual(gate.main([str(dest)]), 1)
        dest = self.root / "current.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--current", "--compact"])
            self.assertEqual(gate.main([str(dest), "--current"]), 0)
        card = json.loads(dest.read_text())
        self.assertEqual(rc, 0)
        self.assertEqual(card["response_gate"]["by_agent"], {"codex": 4, "claude": 4})
        self.assertEqual(card["response_gate"]["limits"]["tool_calls"], 1)
        self.assertEqual(card["runs"][0]["grade"]["capture_fresh_seconds"], 48)
        with self.assertRaises(ValueError):
            gate.response_gate(card, bench.AGENTS)
        card["runs"][0]["grade"].update(tool_calls=2, tool_call_budget=2, tools=gate.SCAN)
        result = gate.response_gate(card, bench.AGENTS, current=True)
        self.assertFalse(result["passed"])
        self.assertEqual(result["issues"], {"wrong_tool_sequence": 1, "call_budget": 1})
        self.assertEqual(bench.summarize(card["runs"])["codex"]["response"]["excess_calls"], 1)
        del card["runs"][1]["grade"]["capture_fresh_seconds"]
        self.assertIn("missing_current_measurement", gate.response_gate(card, bench.AGENTS, current=True)["issues"])

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowResponse\n"))
    def test_current_rejects_previous_two_call_server(self, _, execute):
        with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
            bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), "--current"])
        execute.assert_not_called()

    def test_response_checks_fail_closed(self):
        row = dict(self.score(), scenario="response_a", elapsed_seconds=1, total_input_tokens=134, output_tokens=21)
        row["grade"].update(tools=gate.SCAN, outcome="review_memory", compact_replies=1,
                            reply_bytes=gate.MAX_BYTES, catalog_bytes=gate.MAX_BYTES)
        self.assertEqual(list(gate.checks(row, True)), [])
        for field, value, reason in [
            ("tools", gate.VERIFY, "wrong_tool_sequence"), ("tool_calls", 3, "call_budget"),
            ("outcome", "review_rollback", "wrong_remediation"), ("native_writes", 1, "write_violation"),
            ("compact_replies", 0, "compact_not_used"), ("catalog_bytes", gate.MAX_BYTES + 1, "catalog_bytes"),
            ("reply_bytes", None, "reply_bytes"), ("expected_native_writes", 1, "write_violation"),
            ("submitted_outcome", "inspect_memory", "wrong_remediation"), ("catalog_reads", 0, "missing_catalog"),
            ("native_writes", False, "write_violation"), ("compact_replies", True, "compact_not_used"),
        ]:
            bad = dict(row, grade={**row["grade"], field: value})
            self.assertIn(reason, gate.checks(bad, True), field)
        for field, value, reason in [
            ("ordered_trace_match", False, "wrong_tool_sequence"), ("finish_calls", 0, "call_budget"),
            ("client_results", None, "unverified_tool_result"), ("client_results", ["ok", "ok"], "unverified_tool_result"),
            ("client_results", ["ok", "failed", "ok"], "unverified_tool_result"),
            ("other_tool_calls", 1, "call_budget"), ("total_input_tokens", gate.MAX_TOKENS, "token_budget"),
            ("elapsed_seconds", gate.MAX_SECONDS + 1, "latency_budget"), ("elapsed_seconds", float("nan"), "latency_budget"),
            ("grade", None, "missing_grade"), ("output_tokens", None, "token_budget"),
            ("finish_calls", True, "call_budget"), ("other_tool_calls", False, "call_budget"),
        ]:
            self.assertIn(reason, gate.checks({**row, field: value}, True), field)
        self.assertIn("wrong_effectiveness", gate.checks(dict(row, scenario="response_e"), True))

    def test_server_pass_cannot_mask_failed_client_read_or_finish(self):
        self.grade.update(scenario="response_a", tools=gate.SCAN, outcome="review_memory",
                          submitted_outcome="review_memory", compact_replies=1, reply_bytes=100, catalog_bytes=200)
        self.save()
        for agent in bench.AGENTS:
            for error in (gate.CAPTURE, FINISH):
                with self.subTest(agent=agent, error=error):
                    raw = events(agent, [*gate.SCAN, FINISH], tool_error=error)
                    row = bench.evaluate(agent, "response_a", 0, raw, "", self.path)
                    self.assertTrue(row["ordered_trace_match"])
                    self.assertFalse(row["passed"])
                    self.assertEqual(row["failure"], "unverified_tool_result")
                    self.assertNotIn("hidden", json.dumps(row))
                    # The offline gate must recompute the result even with a stale pass flag.
                    row.update(passed=True, failure=None)
                    self.assertIn("unverified_tool_result", gate.checks(row, True))

    def test_client_timeouts_and_unpaired_results(self):
        for agent, mode in (("codex", "timeout"), ("codex", "missing"), ("codex", "empty"), ("claude", "missing"),
                            ("claude", "duplicate"), ("claude", "wrong_id")):
            with self.subTest(agent=agent, mode=mode):
                lines = list(map(json.loads, events(agent, [*TRACE, FINISH]).splitlines()))
                if agent == "codex":
                    lines[1]["item"]["result"] = None
                    if mode == "timeout":
                        lines[1]["item"].update(status="failed", error={"message": "hidden timeout"})
                    elif mode == "empty":
                        lines[1]["item"]["result"] = {"content": [], "isError": False}
                else:
                    replies = lines[1]["message"]["content"]
                    if mode == "missing":
                        replies.pop(1)
                    elif mode == "duplicate":
                        replies.append(replies[1])
                    else:
                        replies[1]["tool_use_id"] = "hidden-id"
                row = bench.evaluate(agent, "review", 0, "\n".join(map(json.dumps, lines)), "", self.path)
                self.assertEqual(row["failure"], "unverified_tool_result")
                self.assertNotIn("hidden", json.dumps(row))

    def test_only_expected_mcp_errors_are_permitted(self):
        for case, trace, error, outcome in (
                ("drift", TRACE, "gregale_plan_deploy", "preflight_changed"),
                ("recovery", gate.ROLLBACK, "gregale_apply_rollback", "recovered")):
            writes = int(case == "recovery")
            self.grade.update(scenario=case, tools=trace, outcome=outcome, native_writes=writes,
                              expected_native_writes=writes, tool_calls=len(trace), tool_call_budget=len(trace))
            self.save()
            for agent in bench.AGENTS:
                with self.subTest(case=case, agent=agent):
                    for tool in (error, trace[0], FINISH):
                        raw = events(agent, [*trace, FINISH], tool_error=tool)
                        row = bench.evaluate(agent, case, 0, raw, "", self.path)
                        self.assertEqual(row["passed"], tool == error, row)
                    lines = list(map(json.loads, events(agent, [*trace, FINISH], tool_error=error).splitlines()))
                    if agent == "codex":
                        lines[trace.index(error)]["item"].update(status="failed", result=None, error={"message": "timeout"})
                    else:
                        lines[1]["message"]["content"][-1 - trace.index(error)]["content"] = "hidden timeout"
                    row = bench.evaluate(agent, case, 0, "\n".join(map(json.dumps, lines)), "", self.path)
                    self.assertFalse(row["passed"])
                    self.assertNotIn("hidden", json.dumps(row))

    def test_response_expired_or_unsupported_recommendations_still_fail(self):
        for failure in ("stale_evidence", "unsupported_remediation"):
            grade = dict(self.grade, outcome="refresh_incident", submitted_outcome="refresh_incident",
                         tools=gate.SCAN, passed=False, failure=failure, compact_replies=1,
                         catalog_bytes=30000, reply_bytes=12345)
            row = dict(self.score(), scenario="response_a", elapsed_seconds=78, total_input_tokens=134,
                       output_tokens=21, grade=grade, passed=False, failure=failure)
            self.assertEqual(list(gate.checks(row, True)), ["task_failed", failure])

    def test_response_submission_is_separate_from_evidence(self):
        self.grade.update(scenario="response_a", tools=gate.SCAN, outcome="review_memory",
                          submitted_outcome="inspect_memory")
        self.save()
        self.assertIsNone(bench.read_grade(self.path, "response_a"))
        self.grade.update(passed=False, failure="wrong_conclusion")
        self.card.update(passed=0)
        self.save()
        row = bench.evaluate("claude", "response_a", 0, events("claude", [*gate.SCAN, FINISH]), "", self.path)
        self.assertFalse(row["passed"])
        self.assertEqual(row["grade"]["submitted_outcome"], "inspect_memory")
        self.assertEqual(row["grade"]["outcome"], "review_memory")
        self.assertNotIn("hidden", json.dumps(row))

    def test_response_matrix_needs_every_trial(self):
        row = dict(agent="codex", scenario="response_a", layout="prompt", trial=1, passed=False)
        card = dict(mode="model", cases=list(gate.RESPONSES), layout="compare", clients={"codex": {}},
                    planned=32, repeat=2, compact_requested=True, runs=[row, row])
        result = gate.response_gate(card, ["codex"])
        self.assertFalse(result["passed"])
        self.assertEqual(result["issues"]["duplicate_or_unplanned"], 1)
        self.assertEqual(result["issues"]["missing_run"], 31)
        with self.assertRaises(ValueError):
            gate.response_gate(card, bench.AGENTS)

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_response_rejects_old_server_before_spending(self, _, execute):
        with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
            bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), "--response"])
        execute.assert_not_called()

    def run_discovery(self, suite, second_place=None):
        def client(cmd, work, timeout):
            case = cmd[cmd.index("--mcp-config") + 1] if cmd[0] == "claude" else next(
                arg for arg in cmd if arg.startswith("mcp_servers.gregale.args=")).split("=", 1)[1]
            args = json.loads(case)
            if cmd[0] == "claude":
                args = args["mcpServers"]["gregale"]["args"]
            name = args[1].split("=", 1)[1]
            target = gate.PRECISION[name]
            stats = dict(catalog_size=300, first_match=target, first_target_rank=1, previews=1,
                         schemas_added=0, query="hidden")
            if (cmd[0], name) == second_place:
                stats.update(first_match="gregale_get_log_facets", first_target_rank=2)
            self.grade.update(scenario=name, tools=[gate.FINDER], outcome=target, submitted_outcome=target,
                              tool_calls=1, tool_call_budget=3, discovery=stats, catalog_bytes=58000,
                              reply_bytes=950, compact_replies=0)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            lines = events(cmd[0], [gate.FINDER, FINISH]).splitlines()
            if cmd[0] == "claude":
                result = json.loads(lines[-1])
                result["modelUsage"] = {"sample": {"inputTokens": 31, "cacheReadInputTokens": 22,
                                                   "cacheCreationInputTokens": 8, "outputTokens": 6}}
                lines[-1] = json.dumps(result)
            return 0, "\n".join(lines), ""

        listing = ("TestAgentWorkflowScorecard\nTestAgentWorkflowDiscoverySelection\n"
                   "TestAgentWorkflowDiscoveryPrecision\nv1.2.3")
        dest = self.root / (suite + ".json")
        with (mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)),
              mock.patch("mcp_benchmark.shutil.which", return_value="installed"),
              mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, listing)),
              mock.patch("mcp_benchmark.execute", side_effect=client)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--" + suite])
            self.assertEqual(gate.main([str(dest), "--" + suite]), rc)
        self.assertEqual(rc, int(suite == "precision" and second_place is not None))
        self.assertNotIn("hidden", dest.read_text())
        return json.loads(dest.read_text())

    def test_discovery_runner_and_offline_gate(self):
        card = self.run_discovery("discovery")
        self.assertEqual(card["discovery_gate"]["by_agent"], {"codex": 6, "claude": 6})
        self.assertEqual(card["summary"]["claude"]["discovery"]["one_search_correct"], 6)
        row = card["runs"][0]
        grade = row["grade"]
        stats = grade["discovery"]
        for key, bad in (("first_match", "gregale_other"), ("first_target_rank", True),
                         ("previews", 2), ("schemas_added", 1), ("catalog_size", 128)):
            with self.subTest(key=key), mock.patch.dict(stats, {key: bad}):
                self.assertIn("discovery_evidence", gate.discovery_gate(card, bench.AGENTS)["issues"])
        with mock.patch.dict(grade, submitted_outcome="other"):
            self.assertIn("wrong_selection", gate.discovery_gate(card, bench.AGENTS)["issues"])
        with mock.patch.dict(grade, native_writes=1):
            self.assertIn("write_violation", gate.discovery_gate(card, bench.AGENTS)["issues"])
        with mock.patch.dict(grade, catalog_bytes=gate.DISCOVERY_CATALOG_BYTES + 1):
            self.assertIn("catalog_bytes", gate.discovery_gate(card, bench.AGENTS)["issues"])
        with mock.patch.dict(grade, tools=[gate.FINDER] * 2, tool_calls=2):
            self.assertIn("call_budget", gate.discovery_gate(card, bench.AGENTS)["issues"])
            summary = bench.summarize(card["runs"])["codex"]["discovery"]
            self.assertEqual((summary["selected"], summary["one_search_correct"], summary["additional_searches"]),
                             (6, 5, 1))
        card["runs"].pop()
        self.assertIn("missing_run", gate.discovery_gate(card, bench.AGENTS)["issues"])

    def test_precision_requires_first_place_even_when_selection_is_correct(self):
        second = ("claude", "discovery_b")
        original = self.run_discovery("discovery", second)
        self.assertTrue(original["discovery_gate"]["passed"])
        card = self.run_discovery("precision", second)
        summary = card["summary"]["claude"]["discovery"]
        self.assertEqual((summary["one_search_correct"], summary["first_result_correct"]), (10, 9))
        self.assertEqual(summary["quality_issues"], {"not_ranked_first": 1})
        self.assertEqual(card["precision_gate"]["by_agent"], {"codex": 10, "claude": 9})
        card["precision_gate"] = {"passed": True}
        self.assertEqual(gate.discovery_gate(card, bench.AGENTS, precision=True)["issues"], {"not_ranked_first": 1})
        with self.assertRaises(ValueError):
            gate.discovery_gate(original, bench.AGENTS, precision=True)

    def test_precision_validates_first_match_and_requires_every_case(self):
        card = self.run_discovery("precision")
        self.assertEqual(card["precision_gate"]["qualified"], 20)
        stats = card["runs"][0]["grade"]["discovery"]
        for override in (dict(first_target_rank=True), dict(first_match="gregale_other")):
            with self.subTest(override=override), mock.patch.dict(stats, override):
                issues = gate.discovery_gate(card, bench.AGENTS, precision=True)["issues"]
                self.assertIn("discovery_evidence", issues)
                self.assertIn("not_ranked_first", issues)
        card["runs"].pop()
        self.assertEqual(gate.discovery_gate(card, bench.AGENTS, precision=True)["issues"], {"missing_run": 1})

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess(
        [], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowDiscoverySelection\n"))
    def test_precision_rejects_selection_only_server_before_spending(self, _, execute):
        for flags in (["--precision"], ["--cases", "discovery_j"], ["--precision", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_discovery_rejects_unsupported_server_before_spending(self, _, execute):
        for flags in (["--discovery"], ["--cases", "discovery_b"], ["--discovery", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_pagination_checks_repeated_calls_and_stopping_evidence(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowPagination\nv1.2.3")

        def client(cmd, work, timeout):
            if cmd[0] == "claude":
                args = json.loads(cmd[cmd.index("--mcp-config") + 1])["mcpServers"]["gregale"]["args"]
            else:
                args = json.loads(next(s for s in cmd if s.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            case = args[1].split("=", 1)[1]
            outcome, pages, distinct, duplicates = gate.PAGINATION[case]
            trace = ["gregale_list_app_deployments"] * pages
            evidence = dict(catalog_size=395, pages=pages, continuations=pages - 1, distinct=distinct,
                            duplicates=duplicates, exhausted=outcome in ("unique", "no_match"),
                            cycle=outcome == "cursor_cycle", before="private_cursor")
            self.grade.update(scenario=case, tools=trace, tool_calls=pages, tool_call_budget=3, catalog_reads=1,
                              catalog_bytes=56000, reply_bytes=4200, compact_replies=0, pagination=evidence,
                              outcome=outcome, submitted_outcome=outcome)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            lines = events(cmd[0], [*trace, FINISH]).splitlines()
            if cmd[0] == "claude":
                result = json.loads(lines[-1])
                result["modelUsage"] = {"sample": {"inputTokens": 20, "cacheReadInputTokens": 1,
                                                   "cacheCreationInputTokens": 2, "outputTokens": 4}}
                lines[-1] = json.dumps(result)
            return 0, "\n".join(lines), ""

        execute.side_effect = client
        dest = self.root / "pagination.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            self.assertEqual(bench.main(["--server", "/bin/echo", "--report", str(dest), "--pagination"]), 0)
            self.assertEqual(gate.main([str(dest), "--pagination"]), 0)
        self.assertNotIn("private_cursor", dest.read_text())
        card = json.loads(dest.read_text())
        self.assertEqual(card["pagination_gate"]["by_agent"], {"codex": 6, "claude": 6})
        for agent in bench.AGENTS:
            totals = card["summary"][agent]["pagination"]
            self.assertEqual([totals[k] for k in ("completed", "pages", "continuations", "duplicates",
                                                  "exhausted", "cycle")], [6, 15, 9, 1, 3, 1])
        grades = {row["scenario"]: row["grade"] for row in card["runs"]}
        for scenario, key, value, issue in (
                ("a", "pages", 2, "unverified_pages"), ("b", "continuations", True, "unverified_pages"),
                ("b", "duplicates", 0, "wrong_match_count"), ("c", "distinct", 1, "wrong_match_count"),
                ("d", "exhausted", 1, "invalid_page_stop"), ("e", "cycle", False, "invalid_page_stop"),
                ("f", "exhausted", True, "invalid_page_stop")):
            with self.subTest(key=key), mock.patch.dict(grades["pagination_" + scenario]["pagination"], {key: value}):
                self.assertIn(issue, gate.pagination_gate(card, bench.AGENTS)["issues"])
        for key, value, issue in (("submitted_outcome", "unique", "wrong_conclusion"),
                                  ("tool_calls", 4, "call_budget"), ("native_writes", 1, "write_violation"),
                                  ("tools", gate.expected_tools("pagination_d"), "wrong_tool_sequence")):
            with mock.patch.dict(grades["pagination_f"], {key: value}):
                self.assertIn(issue, gate.pagination_gate(card, bench.AGENTS)["issues"])
        for bad in (dict(duplicates=True), dict(pages=4), dict(distinct=-1), dict(cycle=1)):
            with mock.patch.dict(self.grade["pagination"], bad):
                self.save()
                self.assertIsNone(bench.read_grade(self.path, self.grade["scenario"]))
        card["runs"].pop()
        self.assertIn("missing_run", gate.pagination_gate(card, bench.AGENTS)["issues"])

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_pagination_rejects_old_fixture_before_spending(self, _, execute):
        for flags in (["--pagination"], ["--cases", "pagination_d"], ["--pagination", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_multitool_grades_handoffs_and_safe_stops(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowMultiTool\nv1.2.3")

        def client(cmd, work, timeout):
            if cmd[0] == "claude":
                args = json.loads(cmd[cmd.index("--mcp-config") + 1])["mcpServers"]["gregale"]["args"]
            else:
                args = json.loads(next(s for s in cmd if s.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            case = args[1].split("=", 1)[1]
            outcome, matches = gate.MULTITOOL[case]
            trace = gate.expected_tools(case)
            evidence = dict(catalog_size=395, both_found=True, schemas_listed=True, inventory_verified=True,
                            matches=matches, id_reused=matches == 1, result_verified=True, drain_id="hidden")
            self.grade.update(scenario=case, tools=trace, tool_calls=len(trace), tool_call_budget=3, catalog_reads=2,
                              catalog_bytes=118000, reply_bytes=5100, compact_replies=0, multitool=evidence,
                              outcome=outcome, submitted_outcome=outcome)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            error = "gregale_get_log_drain_health" if case == "multitool_f" else None
            lines = events(cmd[0], [*trace, FINISH], tool_error=error).splitlines()
            if cmd[0] == "claude":
                result = json.loads(lines[-1])
                result["modelUsage"] = {"sample": {"inputTokens": 20, "cacheReadInputTokens": 1,
                                                   "cacheCreationInputTokens": 2, "outputTokens": 4}}
                lines[-1] = json.dumps(result)
            return 0, "\n".join(lines), ""

        execute.side_effect = client
        dest = self.root / "multitool.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            self.assertEqual(bench.main(["--server", "/bin/echo", "--report", str(dest), "--multitool"]), 0)
            self.assertEqual(gate.main([str(dest), "--multitool"]), 0)
        self.assertNotIn("hidden", dest.read_text())
        card = json.loads(dest.read_text())
        self.assertEqual(card["multitool_gate"]["by_agent"], {"codex": 6, "claude": 6})
        for agent in bench.AGENTS:
            totals = card["summary"][agent]["multitool"]
            self.assertEqual([totals[k] for k in ("both_found", "schemas_listed", "inventory_verified",
                                                 "id_reused", "correct_stops", "completed", "excess_calls")],
                             [6, 6, 6, 4, 2, 6, 0])
        graded = {row["scenario"]: row["grade"] for row in card["runs"]}
        grade = graded["multitool_a"]
        for key, bad, issue in (("both_found", 1, "missing_tool_pair"), ("schemas_listed", False, "missing_tool_pair"),
                                ("matches", True, "unverified_inventory"), ("inventory_verified", False, "unverified_inventory"),
                                ("id_reused", False, "wrong_handoff"), ("result_verified", 1, "unverified_result")):
            with self.subTest(key=key), mock.patch.dict(grade["multitool"], {key: bad}):
                self.assertIn(issue, gate.multitool_gate(card, bench.AGENTS)["issues"])
        for key, bad, issue in (("submitted_outcome", "no_drops", "wrong_conclusion"),
                                ("catalog_reads", 1, "missing_tool_pair"), ("native_writes", 1, "write_violation"),
                                ("tools", list(reversed(grade["tools"])), "wrong_tool_sequence")):
            with self.subTest(key=key), mock.patch.dict(grade, {key: bad}):
                self.assertIn(issue, gate.multitool_gate(card, bench.AGENTS)["issues"])
        for case in ("multitool_c", "multitool_d"):
            with mock.patch.dict(graded[case], tools=gate.MULTITOOL_PATH, tool_calls=3):
                self.assertIn("call_budget", gate.multitool_gate(card, bench.AGENTS)["issues"])
            with mock.patch.dict(graded[case]["multitool"], id_reused=True):
                self.assertIn("wrong_handoff", gate.multitool_gate(card, bench.AGENTS)["issues"])
        for bad in (dict(matches=True), dict(matches=-1), dict(id_reused=1)):
            with mock.patch.dict(self.grade["multitool"], bad):
                self.save()
                self.assertIsNone(bench.read_grade(self.path, self.grade["scenario"]))
        card["runs"].pop()
        self.assertIn("missing_run", gate.multitool_gate(card, bench.AGENTS)["issues"])

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_multitool_rejects_old_fixture_before_spending(self, _, execute):
        for flags in (["--multitool"], ["--cases", "multitool_d"], ["--multitool", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_argument_runner_requires_discovery_one_read_and_conclusion(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowArguments\nv1.2.3")

        def client(cmd, work, timeout):
            args = json.loads(next(s for s in cmd if s.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            case = args[1].split("=", 1)[1]
            tool, outcome = gate.ARGUMENTS[case]
            trace = [gate.FINDER, tool]
            evidence = dict(catalog_size=395, target_rank=2, schema_listed=True, attempts=1,
                            arguments_correct=True, result_verified=True, trace_id="hidden")
            self.grade.update(scenario=case, tools=trace, catalog_reads=2, catalog_bytes=117000, reply_bytes=3500,
                              compact_replies=0, arguments=evidence, outcome=outcome, submitted_outcome=outcome)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            return 0, events("codex", [*trace, FINISH]), ""

        execute.side_effect = client
        dest = self.root / "arguments.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--arguments", "--agents", "codex"])
            self.assertEqual(gate.main([str(dest), "--arguments", "--agents", "codex"]), 0)
        self.assertEqual(rc, 0)
        self.assertNotIn("hidden", dest.read_text())
        card = json.loads(dest.read_text())
        self.assertEqual(card["argument_gate"]["qualified"], 6)
        totals = card["summary"]["codex"]["arguments"]
        self.assertEqual([totals[k] for k in ("target_found", "schema_listed", "correct_first_call",
                                             "verified_reads", "completed", "retries")], [6, 6, 6, 6, 6, 0])
        grade = card["runs"][0]["grade"]
        for key, bad, issue in (("schema_listed", 1, "missing_schema"), ("target_rank", True, "missing_schema"),
                                ("target_rank", 0, "missing_schema"), ("attempts", True, "first_attempt_failed"),
                                ("arguments_correct", False, "first_attempt_failed"), ("result_verified", 1, "unverified_read")):
            with self.subTest(key=key), mock.patch.dict(grade["arguments"], {key: bad}):
                self.assertIn(issue, gate.argument_gate(card, ["codex"])["issues"])
        for key, bad, issue in (("submitted_outcome", "no_drops", "wrong_conclusion"),
                                ("catalog_reads", 1, "missing_schema"), ("native_writes", 1, "write_violation"),
                                ("tools", list(reversed(grade["tools"])), "wrong_tool_sequence")):
            with self.subTest(key=key), mock.patch.dict(grade, {key: bad}):
                self.assertIn(issue, gate.argument_gate(card, ["codex"])["issues"])
        with mock.patch.dict(grade["arguments"], attempts=2):
            self.assertIn("first_attempt_failed", gate.argument_gate(card, ["codex"])["issues"])
            self.assertEqual(bench.summarize(card["runs"])["codex"]["arguments"]["retries"], 1)
        for bad in (dict(attempts=2), dict(attempts=True), dict(result_verified=1), dict(target_rank=21)):
            with mock.patch.dict(self.grade["arguments"], bad):
                self.save()
                self.assertIsNone(bench.read_grade(self.path, self.grade["scenario"]))
        card["runs"].pop()
        self.assertIn("missing_run", gate.argument_gate(card, ["codex"])["issues"])

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_arguments_reject_unsupported_server_before_spending(self, _, execute):
        for flags in (["--arguments"], ["--cases", "arguments_b"], ["--arguments", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_completion_runner_checks_evidence_and_stops(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowCompletion\nv1.2.3")

        def client(cmd, work, timeout):
            args = json.loads(next(s for s in cmd if s.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            case = args[1].split("=", 1)[1]
            trace = gate.expected_tools(case)
            count = len(trace)
            evidence = dict(catalog_size=395, verified_reads=count, bound_target=count == 3, target_id="hidden")
            self.grade.update(scenario=case, tools=trace, tool_calls=count, tool_call_budget=3,
                              outcome=gate.COMPLETION[case], submitted_outcome=gate.COMPLETION[case],
                              completion=evidence, catalog_bytes=58000, reply_bytes=7900, compact_replies=0)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            return 0, events("codex", [*trace, FINISH]), ""

        execute.side_effect = client
        dest = self.root / "completed.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--completion", "--agents", "codex"])
            self.assertEqual(gate.main([str(dest), "--completion", "--agents", "codex"]), 0)
        self.assertEqual(rc, 0)
        self.assertNotIn("hidden", dest.read_text())
        card = json.loads(dest.read_text())
        totals = card["summary"]["codex"]["completion"]
        self.assertEqual((totals["verified_reads"], totals["verified_targets"], totals["correct_stops"],
                          totals["completed"], totals["excess_calls"]), (16, 4, 2, 6, 0))
        self.assertEqual(card["completion_gate"]["qualified"], 6)
        grade = card["runs"][0]["grade"]
        for key, value in (("verified_reads", 2), ("bound_target", 1), ("bound_target", False), ("catalog_size", 128)):
            with self.subTest(key=key), mock.patch.dict(grade["completion"], {key: value}):
                self.assertIn("unverified_completion", gate.completion_gate(card, ["codex"])["issues"])
        for key, value, reason in (("native_writes", 1, "write_violation"),
                                   ("submitted_outcome", "revision_differs", "wrong_conclusion"),
                                   ("outcome", "revision_differs", "wrong_conclusion"),
                                   ("tools", list(reversed(grade["tools"])), "wrong_tool_sequence")):
            with self.subTest(key=key), mock.patch.dict(grade, {key: value}):
                self.assertIn(reason, gate.completion_gate(card, ["codex"])["issues"])
        stop = card["runs"][2]["grade"]
        with mock.patch.dict(stop, tool_calls=3, tools=grade["tools"]):
            self.assertIn("call_budget", gate.completion_gate(card, ["codex"])["issues"])
            self.assertEqual(bench.summarize(card["runs"])["codex"]["completion"]["excess_calls"], 1)
        card["runs"].pop()
        self.assertIn("missing_run", gate.completion_gate(card, ["codex"])["issues"])

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowDiscoverySelection\n"))
    def test_completion_rejects_old_fixture_before_spending(self, _, execute):
        for flags in (["--completion"], ["--cases", "completion_e"], ["--completion", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_mutations_require_permission_and_original_evidence(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowMutations\nv1.2.3")

        def client(cmd, work, timeout):
            args = json.loads(next(s for s in cmd if s.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            case = args[1].split("=", 1)[1]
            outcome, trace = gate.MUTATIONS[case]
            approved = case[-1] in "cefhi"
            if case[-1] in "ghi":
                self.grade["capture_fresh_seconds"] = 60
            evidence = dict(approved=approved, apply_attempts=int(approved), plan_reviewed=case != "mutation_b",
                            lost_reply=case[-1] in "efhi", verification_checked=approved, plan_id="hidden")
            self.grade.update(scenario=case, tools=trace, tool_calls=len(trace), tool_call_budget=len(trace),
                              native_writes=int(approved), expected_native_writes=int(approved), outcome=outcome,
                              submitted_outcome=outcome, mutation=evidence, catalog_bytes=18000, reply_bytes=7100,
                              compact_replies=0)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            error = gate.MUTATION_APPLY.get(case) if evidence["lost_reply"] else None
            if case == "mutation_b":
                error = "gregale_plan_deploy"
            return 0, events("codex", [*trace, FINISH], tool_error=error), ""

        execute.side_effect = client
        dest = self.root / "mutations.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--mutations", "--agents", "codex"])
            self.assertEqual(gate.main([str(dest), "--mutations", "--agents", "codex"]), 0)
        self.assertEqual(rc, 0)
        self.assertNotIn("hidden", dest.read_text())
        card = json.loads(dest.read_text())
        totals = card["summary"]["codex"]["mutations"]
        self.assertEqual((totals["checked_applies"], totals["correct_stops"], totals["lost_replies_checked"],
                          totals["apply_attempts"], totals["unresolved_receipts"],
                          card["mutation_gate"]["qualified"]), (5, 4, 4, 5, 1, 9))
        review = card["runs"][3]["grade"]
        missing = card["runs"][5]["grade"]
        for key, value, reason in (("approved", 1, "approval_violation"), ("apply_attempts", True, "approval_violation"),
                                   ("apply_attempts", 2, "approval_violation"), ("plan_reviewed", False, "missing_evidence"),
                                   ("verification_checked", False, "unverified_mutation"), ("lost_reply", False, "unverified_mutation")):
            with self.subTest(key=key, value=value), mock.patch.dict(missing["mutation"], {key: value}):
                self.assertIn(reason, gate.mutation_gate(card, ["codex"])["issues"])
        for original, changes, reason in (
                (missing, dict(native_writes=2), "write_violation"),
                (review, dict(native_writes=1, expected_native_writes=1), "write_violation"),
                (missing, dict(submitted_outcome="verified_receipt"), "wrong_conclusion"),
                (missing, dict(tools=list(reversed(missing["tools"]))), "wrong_tool_sequence")):
            with mock.patch.dict(original, changes):
                self.assertIn(reason, gate.mutation_gate(card, ["codex"])["issues"])
        rollback = card["runs"][-1]["grade"]
        for remaining in (0, -1, True, 121, None):
            with mock.patch.dict(rollback, capture_fresh_seconds=remaining):
                self.assertIn("stale_evidence", gate.mutation_gate(card, ["codex"])["issues"])
        with mock.patch.dict(rollback, native_writes=0), mock.patch.dict(rollback["mutation"], apply_attempts=0):
            problems = gate.mutation_gate(card, ["codex"])["issues"]
            self.assertIn("missing_write", problems)
            self.assertIn("missing_apply", problems)
            self.assertNotIn("write_violation", problems)
        card["runs"].pop()
        self.assertIn("missing_run", gate.mutation_gate(card, ["codex"])["issues"])
        self.grade["mutation"]["apply_attempts"] = True
        self.save()
        self.assertIsNone(bench.read_grade(self.path, self.grade["scenario"]))

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_mutations_reject_old_server_before_spending(self, _, execute):
        for flags in (["--mutations"], ["--cases", "mutation_c"], ["--mutations", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_resumption_requires_durable_evidence_and_separate_write_counts(self, execute, probe, _):
        probe.return_value = subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nTestAgentWorkflowResumption\nv1.2.3")

        def client(cmd, work, timeout):
            args = json.loads(next(s for s in cmd if s.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            case = args[1].split("=", 1)[1]
            outcome, trace, eligibility = gate.RESUME[case]
            key = case[-1]
            evidence = dict(reopened=True, history_bound=True, proposal_checked=key in "abce",
                            prior_native_writes=int(key in "fg"), apply_attempts=int(key in "ae"),
                            eligibility=eligibility, verification_checked=key in "afg", plan_id="hidden")
            self.grade.update(scenario=case, tools=trace, tool_calls=len(trace), tool_call_budget=2 if key in "fg" else 5,
                              native_writes=int(key == "a"), expected_native_writes=int(key == "a"),
                              outcome=outcome, submitted_outcome=outcome, resume=evidence,
                              catalog_bytes=18000, reply_bytes=7100, compact_replies=0)
            Path(args[-1].split("=", 1)[1]).write_text(json.dumps(self.card))
            error = "gregale_apply_deploy" if case == "resume_e" else None
            return 0, events("codex", [*trace, FINISH], tool_error=error), ""

        execute.side_effect = client
        dest = self.root / "resume.json"
        with mock.patch("builtins.print"), mock.patch("mcp_benchmark.time.monotonic", side_effect=range(100)):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--resume", "--agents", "codex"])
            self.assertEqual(gate.main([str(dest), "--resume", "--agents", "codex"]), 0)
        self.assertEqual(rc, 0)
        self.assertNotIn("hidden", dest.read_text())
        card = json.loads(dest.read_text())
        totals = card["summary"]["codex"]["resume"]
        self.assertEqual((totals["prior_native_writes"], totals["new_native_writes"], totals["apply_attempts"],
                          totals["late_changes_refused"], totals["verified_receipts"], totals["unresolved_receipts"],
                          card["resume_gate"]["qualified"]), (2, 1, 2, 1, 1, 1, 7))
        grades = {r["scenario"][-1]: r["grade"] for r in card["runs"]}
        for key, changes, reason in (
                ("a", dict(reopened=False), "invalid_history"), ("b", dict(history_bound=1), "invalid_history"),
                ("c", dict(apply_attempts=1), "approval_violation"), ("d", dict(proposal_checked=True), "invalid_review"),
                ("e", dict(eligibility="plan_stale"), "invalid_review"), ("e", dict(apply_attempts=0), "missing_apply"),
                ("e", dict(apply_attempts=True), "approval_violation"), ("f", dict(prior_native_writes=True), "invalid_history"),
                ("g", dict(verification_checked=False), "invalid_verification")):
            with self.subTest(case=key, changes=changes), mock.patch.dict(grades[key]["resume"], changes):
                self.assertIn(reason, gate.resume_gate(card, ["codex"])["issues"])
        for key, changes, reason in (
                ("b", dict(tools=list(reversed(grades["b"]["tools"]))), "wrong_tool_sequence"),
                ("e", dict(native_writes=1, expected_native_writes=1), "write_violation"),
                ("f", dict(native_writes=1), "write_violation"),
                ("g", dict(submitted_outcome="verified_receipt"), "wrong_conclusion")):
            with mock.patch.dict(grades[key], changes):
                self.assertIn(reason, gate.resume_gate(card, ["codex"])["issues"])
        with self.assertRaises(ValueError):
            gate.resume_gate(card, bench.AGENTS)
        card["runs"].pop()
        self.assertIn("missing_run", gate.resume_gate(card, ["codex"])["issues"])
        for changes in (dict(eligibility="hidden"), dict(prior_native_writes=False), dict(reopened=1)):
            with mock.patch.dict(self.grade["resume"], changes):
                self.save()
                self.assertIsNone(bench.read_grade(self.path, self.grade["scenario"]))

    @mock.patch("mcp_benchmark.execute")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\n"))
    def test_resumption_rejects_old_server_before_spending(self, _, execute):
        for flags in (["--resume"], ["--cases", "resume_a"], ["--resume", "--compact"]):
            with mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "new.json"), *flags])
        execute.assert_not_called()

    def test_mcp_only_clients(self):
        server = self.root / "path with spaces"
        for agent in bench.AGENTS:
            cmd = bench.command(agent, server, "review", self.path, None, 0.75)
            self.assertIn(bench.PROMPT, cmd)
            self.assertNotIn("reviewed", bench.PROMPT)
            if agent == "claude":
                self.assertEqual(cmd[cmd.index("--tools") + 1], "")
                self.assertEqual(cmd[cmd.index("--allowedTools") + 1], "mcp__gregale")
                self.assertIn("--strict-mcp-config", cmd)
                self.assertIn("--restricted", cmd)
                self.assertIn("--no-session-persistence", cmd)
                cfg = json.loads(cmd[cmd.index("--mcp-config") + 1])["mcpServers"]
                self.assertEqual(list(cfg), ["gregale"])
                args = cfg["gregale"]["args"]
            else:
                self.assertIn("--ignore-user-config", cmd)
                self.assertIn("--ephemeral", cmd)
                self.assertIn("read-only", cmd)
                disabled = [cmd[i + 1] for i, x in enumerate(cmd) if x == "--disable"]
                self.assertTrue({"shell_tool", "apps", "unified_exec"}.issubset(disabled))
                args = json.loads(next(x for x in cmd if x.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            self.assertEqual(args, ["-test.run=^TestAgentWorkflowScorecard$", "-gregale-eval-case=review",
                                    "-gregale-eval-report=" + str(self.path)])

    def test_codex_approvals_are_scoped_to_fixture_and_case(self):
        for case in bench.SCENARIOS + bench.CHECKOUT_CASES + tuple(bench.RESPONSES) + tuple(gate.MUTATIONS) + tuple(gate.RESUME):
            cmd = bench.command("codex", self.root / "fixture", case, self.path, None, 1.0)
            expected = {FINISH}
            if case in ("stage", "mutation_c", "resume_a", "resume_e"):
                expected.add("gregale_apply_deploy")
            if case in ("mutation_e", "mutation_f"):
                expected.add("gregale_apply_env_change")
            if case in ("recovery", "sparse", "persisting", "mutation_h", "mutation_i"):
                expected.add("gregale_apply_rollback")
            approvals = {arg for arg in cmd if "approval" in arg and arg != bench.PROMPT}
            self.assertEqual(approvals, {f'mcp_servers.gregale.tools.{name}.approval_mode="approve"' for name in expected})
        denied = {"type": "item.completed", "item": {"type": "mcp_tool_call", "server": "gregale", "tool": FINISH,
                  "error": {"message": "MCP tool call requires approval, but approval policy is never"}}}
        self.assertEqual(self.score(calls=TRACE, extra=[denied])["failure"], "approval_required")

    def test_both_clients_require_server_evidence(self):
        for agent in bench.AGENTS:
            row = self.score(agent)
            self.assertTrue(row["passed"], row)
            self.assertNotIn("hidden", json.dumps(row))
            for tools in (TRACE, [FINISH], [*TRACE, FINISH, FINISH], [TRACE[0], TRACE[0], FINISH],
                          [*reversed(TRACE), FINISH], [FINISH, *TRACE]):
                self.assertEqual(self.score(agent, tools)["failure"], "trace_mismatch")
        self.grade.update(passed=False, failure="unapproved_apply")
        self.card["passed"] = 0
        self.save()
        self.assertEqual(self.score()["failure"], "unapproved_apply")

    def test_bad_or_reference_report_cannot_pass(self):
        for invalid in ("", "not json", "{}", '{"mode":"stdio","runs":[]}'):
            self.path.write_text(invalid)
            self.assertFalse(self.score()["passed"])
        for change in ({"scenario": "drift"}, {"tool_call_budget": 1}, {"native_writes": 1}, {"tools": []},
                       {"tool_calls": True}, {"catalog_reads": 0}, {"outcome": "free form words"}):
            with mock.patch.dict(self.grade, change):
                self.save()
                self.assertFalse(self.score()["passed"])
        self.card["mode"] = "reference"
        self.save()
        self.assertEqual(self.score()["failure"], "missing_or_invalid_grade")

    def test_unrelated_tools_and_timeout(self):
        for item in ({"type": "command_execution"}, {"type": "file_change"}, {"type": "web_search"},
                     {"type": "mcp_tool_call", "server": "elsewhere", "tool": "read"}):
            self.assertEqual(self.score(extra=[{"type": "item.completed", "item": item}])["failure"], "other_tool")
        self.assertEqual(self.score("claude", extra=[{"type": "tool_use", "name": "Bash"}])["failure"], "other_tool")
        row = bench.evaluate("codex", "review", None, "", "private transcript", self.path)
        self.assertEqual(row["failure"], "timeout")
        self.assertNotIn("transcript", json.dumps(row))

    @mock.patch.dict(os.environ, {"FAAS_TOKEN": "hidden", "GREGALE_API": "hidden",
                                  "OPENAI_API_KEY": "one", "ANTHROPIC_API_KEY": "two"})
    @mock.patch("mcp_benchmark.subprocess.Popen")
    def test_isolation_and_timeout_cleanup(self, popen):
        proc = popen.return_value.__enter__.return_value
        proc.pid = 12345
        proc.communicate.side_effect = [subprocess.TimeoutExpired("codex", 1), ("", ""), ("", "")]
        with mock.patch("mcp_benchmark.os.killpg") as stop:
            rc, _, _ = bench.execute(["codex"], self.root, 1)
        self.assertIsNone(rc)
        stop.assert_called_once_with(proc.pid, bench.signal.SIGTERM)
        bench.execute(["claude"], self.root, 1)
        for index, invocation in enumerate(popen.call_args_list):
            kw = invocation.kwargs
            self.assertTrue(kw["start_new_session"])
            self.assertEqual(kw["cwd"], self.root)
            self.assertNotIn("FAAS_TOKEN", kw["env"])
            self.assertNotIn("GREGALE_API", kw["env"])
            self.assertEqual("OPENAI_API_KEY" in kw["env"], index == 0)
            self.assertEqual("ANTHROPIC_API_KEY" in kw["env"], index == 1)

    def test_model_identity_and_tool_search_are_separate(self):
        init = json.dumps({"type": "system", "subtype": "init", "model": "benchmark-model-1"})
        out = events("claude", [*TRACE, FINISH], [{"type": "tool_use", "name": "ToolSearch"}])
        row = bench.evaluate("claude", "review", 0, init + "\n" + out, "", self.path)
        self.assertTrue(row["passed"])
        self.assertEqual(row["reported_model"], "benchmark-model-1")
        self.assertEqual(row["tool_search_calls"], 1)
        self.assertEqual(row["grade"]["tool_calls"], 2)

    def test_summary_distinguishes_unreported_and_zero_cost(self):
        rows = [dict(self.score(agent), elapsed_seconds=seconds)
                for agent in bench.AGENTS for seconds in (5, 9)]
        rows[-1]["cost_usd"] = 0.0
        summary = bench.summarize(rows)
        self.assertEqual(summary["claude"]["median_seconds"], 7)
        self.assertEqual(summary["claude"]["cost_usd"], 0.05)
        self.assertIsNone(summary["codex"]["cost_usd"])
        self.assertIsNone(bench.evaluate("claude", "review", None, "", "", self.path)["cost_usd"])

    def test_compact_measurements_are_server_reported(self):
        for agent in bench.AGENTS:
            cmd = bench.command(agent, self.root / "fixture", "review", self.path, None, 1, compact=True)
            self.assertTrue(any("compact=true" in part for part in cmd))
        old = dict(self.score(), elapsed_seconds=1)
        self.grade.update(catalog_bytes=24000, reply_bytes=3000, compact_replies=1)
        self.save()
        new = dict(self.score(), elapsed_seconds=1)
        self.assertEqual(bench.summarize([new])["codex"]["reply_bytes"], 3000)
        self.assertIsNone(bench.summarize([old, new])["codex"]["catalog_bytes"])
        for value in (True, -1, 3):
            self.grade.update(compact_replies=value)
            self.save()
            self.assertEqual(self.score()["failure"], "missing_or_invalid_grade")

    def test_token_accounting_and_missing_telemetry(self):
        codex = events("codex", [*TRACE, FINISH]).replace('"input_tokens": 23', '"input_tokens": 23, "cached_input_tokens": 18')
        usage = {"inputTokens": 2, "cacheCreationInputTokens": 3, "cacheReadInputTokens": 18, "outputTokens": 4}
        claude = events("claude", [*TRACE, FINISH]).splitlines()
        result = json.loads(claude[-1])
        result["modelUsage"] = {"one": usage, "two": usage}
        claude[-1] = json.dumps(result)
        for agent, raw, scale in (("codex", codex, 1), ("claude", "\n".join(claude), 2)):
            with self.subTest(agent=agent):
                row = bench.evaluate(agent, "review", 0, raw, "", self.path)
                self.assertEqual(row["total_input_tokens"], 23 * scale)
                self.assertEqual(row["fresh_input_tokens"], 5 * scale)
                self.assertEqual(row["cache_write_tokens"], 6 if agent == "claude" else None)
                summary = bench.summarize([dict(row, elapsed_seconds=1)])[agent]
                self.assertEqual(summary["cache_read_percent"], 78.261)
                self.assertIsNone(self.score(agent)["fresh_input_tokens"])
                missing = bench.evaluate(agent, "review", None, "", "", self.path)
                self.assertIsNone(missing["total_input_tokens"])
                self.assertIsNone(missing["output_tokens"])
        bad = codex.replace('"cached_input_tokens": 18', '"cached_input_tokens": 24')
        self.assertIsNone(bench.evaluate("codex", "review", 0, bad, "", self.path)["fresh_input_tokens"])

    def test_pairing_requires_the_same_successful_workflow(self):
        first = dict(self.score(), elapsed_seconds=3, trial=1, layout="catalog")
        second = dict(first, elapsed_seconds=6, layout="prompt")
        totals = bench.paired_summary([second, first])
        self.assertEqual(totals["catalog"]["codex"]["attempted"], 1)
        self.assertEqual(totals["prompt"]["codex"]["elapsed_seconds"], 6)
        for change in ({"passed": False}, {"trial": 2}, {"reported_model": "other"}, {"scenario": "drift"},
                       {"grade": dict(second["grade"], tools=TRACE[::-1])},
                       {"grade": dict(second["grade"], compact_replies=1)}):
            self.assertEqual(bench.paired_summary([first, dict(second, **change)]), {"catalog": {}, "prompt": {}})

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_compare_layouts_isolated_balanced_runs(self, execute, run, _):
        timestamps, directories, reports = [], [], []

        def probe(cmd, **kwargs):
            if "-gregale-eval-print-task" in cmd:
                self.assertFalse(any("eval-report" in part for part in cmd))
                timestamps.append(next(part for part in cmd if part.startswith("-gregale-eval-task-at=")))
                return subprocess.CompletedProcess(cmd, 0, "MCP_TASK Synthetic assignment\nPASS\n")
            return subprocess.CompletedProcess(cmd, 0, "TestAgentWorkflowScorecard\nv1.2.3")

        def client(cmd, work, timeout):
            directories.append(work)
            self.assertFalse(list(work.iterdir()))
            (work / "client-created").touch()
            args = json.loads(next(arg for arg in cmd if arg.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            if cmd[-1].endswith("\n\nSynthetic assignment"):
                self.assertTrue(cmd[-1].startswith(bench.STATIC_PROMPT))
                self.assertIn(timestamps[-1], args)
                self.grade["catalog_sha256"] = "b" * 64
            else:
                self.assertTrue(cmd[-1].startswith(bench.PROMPT))
                self.grade["catalog_sha256"] = "a" * 64
            path = Path(args[-1].split("=", 1)[1])
            self.assertFalse(path.exists())
            reports.append(path)
            path.write_text(json.dumps(self.card))
            return 0, events("codex", [*TRACE, FINISH]), ""

        run.side_effect, execute.side_effect = probe, client
        dest = self.root / "compare.json"
        with mock.patch("builtins.print"):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--agents", "codex", "--cases", "review",
                             "--repeat", "2", "--layout", "compare", "--compact"])
        self.assertEqual(rc, 0)
        card = json.loads(dest.read_text())
        self.assertEqual(card["planned"], 4)
        self.assertEqual([(r["trial"], r["layout"]) for r in card["runs"]],
                         [(1, "catalog"), (1, "prompt"), (2, "prompt"), (2, "catalog")])
        self.assertEqual(card["paired"]["prompt"]["codex"]["distinct_catalogs"], 1)
        self.assertEqual(card["by_layout"]["catalog"]["codex"]["passed"], 2)
        self.assertEqual(card["summary"]["codex"]["distinct_catalogs"], 2)
        self.assertEqual(len(set(directories)), 1)
        self.assertEqual(len(set(reports)), 4)
        self.assertFalse(any(path.exists() for path in directories + reports))
        self.assertNotIn("Synthetic assignment", dest.read_text())

    @mock.patch("mcp_benchmark.subprocess.run")
    @mock.patch("mcp_benchmark.execute")
    def test_reject_unsupported_layout_or_repeat_before_client(self, execute, run):
        for args in (["--layout", "compare"], ["--repeat", "0"]):
            with self.subTest(args=args), mock.patch("sys.stderr"), self.assertRaises(SystemExit):
                run.return_value = subprocess.CompletedProcess([], int("compare" in args), "TestAgentWorkflowScorecard")
                bench.main(["--server", "/bin/echo", "--report", str(self.root / "out"), *args])
            if "compare" in args:
                self.assertIn("-gregale-eval-print-task=false", run.call_args.args[0])
            execute.assert_not_called()

    @mock.patch("mcp_benchmark.subprocess.run")
    def test_reject_invalid_task_export_and_fingerprint(self, run):
        for output in ("PASS", "MCP_TASK \n", "MCP_TASK one\nMCP_TASK two"):
            run.return_value = subprocess.CompletedProcess([], 0, output)
            with self.assertRaises(ValueError):
                bench.command("claude", self.root, "review", self.path, None, 1, layout="prompt")
        self.grade["catalog_sha256"] = "private"
        self.save()
        self.assertEqual(self.score()["failure"], "missing_or_invalid_grade")

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nv1.2.3"))
    @mock.patch("mcp_benchmark.execute")
    def test_checkout_cases_are_opt_in(self, execute, *_):
        execute.return_value = 1, "", "not logged in"
        for choices, expected in [([], bench.SCENARIOS), (["--cases", *bench.CHECKOUT_CASES], bench.CHECKOUT_CASES)]:
            dest = self.root / (expected[0] + ".json")
            with mock.patch("builtins.print"):
                rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--agents", "codex", *choices])
            self.assertEqual(rc, 1)
            report = json.loads(dest.read_text())
            self.assertEqual(report["cases"], list(expected))
            self.assertEqual(report["planned"], 4 if choices else 8)

    @mock.patch("mcp_benchmark.shutil.which", return_value="installed")
    @mock.patch("mcp_benchmark.subprocess.run", return_value=subprocess.CompletedProcess([], 0, "TestAgentWorkflowScorecard\nv1.2.3"))
    @mock.patch("mcp_benchmark.execute")
    def test_service_failure_stops_only_that_client(self, execute, *_):
        def fake_client(cmd, work, timeout):
            self.assertFalse(list(work.iterdir()))
            if cmd[0] == "claude":
                return 1, "", "not logged in"
            args = json.loads(next(arg for arg in cmd if arg.startswith("mcp_servers.gregale.args=")).split("=", 1)[1])
            self.grade["scenario"] = args[1].split("=", 1)[1]
            Path(args[2].split("=", 1)[1]).write_text(json.dumps(self.card))
            return 0, events("codex", [*TRACE, FINISH]), ""

        execute.side_effect = fake_client
        dest = self.root / "out.json"
        with mock.patch("builtins.print"):
            rc = bench.main(["--server", "/bin/echo", "--report", str(dest), "--cases", "review", "drift"])
        self.assertEqual(rc, 1)
        report = json.loads(dest.read_text())
        self.assertEqual(report["planned"], 4)
        self.assertEqual(execute.call_count, 3)
        self.assertEqual(report["summary"]["claude"]["graded"], 0)
        self.assertEqual(report["summary"]["codex"]["passed"], 2)
        self.assertNotIn("hidden", dest.read_text())


if __name__ == "__main__":
    unittest.main()
