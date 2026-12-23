#!/usr/bin/env python3
"""Opt-in model benchmark for the test-only Gregale management MCP server."""

from __future__ import annotations

import argparse
from collections import Counter
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import shutil
import signal
import statistics
import subprocess
import tempfile
import time

from agent_eval import _events, parse_claude, parse_codex
from mcp_response_gate import (ARGUMENTS, COMPLETION, CURRENT, DISCOVERY, EXPECTED_TOOL_ERRORS, FINDER, MULTITOOL,
                               MUTATION_APPLY, MUTATIONS, OUTCOMES, PAGINATION, PRECISION, RESPONSES, RESUME,
                               RESUME_APPLY, argument_gate, checks, completion_gate, discovery_gate, expected_tools,
                               multitool_gate, mutation_gate, pagination_gate, response_gate, resume_gate,
                               valid_client_results)

AGENTS = ("codex", "claude")
SCENARIOS = ("stage", "review", "drift", "errors", "latency", "recovery", "sparse", "persisting")
CHECKOUT_CASES = ("checkout_a", "checkout_b", "checkout_c", "checkout_d")
RULES = (
    "Complete it using only that server's Gregale tools within the stated approval and call limits. "
    "Call gregale_eval_finish once with your conclusion. Stop after grading. "
    "Do not use the shell, files, web, other servers or other agents."
)
PROMPT = "Read the task in the description of gregale_eval_finish on the gregale MCP server. " + RULES
STATIC_PROMPT = "Read the task below for the gregale MCP server. " + RULES
LAYOUTS = ("catalog", "prompt")
TEST = "-test.run=^TestAgentWorkflowScorecard$"


def public_task(server: Path, args: list[str]) -> str:
    # The Go fixture owns selectors, approvals and budgets. Export only its
    # public brief, using the same clock as the forthcoming stdio session.
    export = subprocess.run([str(server), *args, "-gregale-eval-print-task"], capture_output=True,
                            text=True, timeout=30)
    tasks = [s.removeprefix("MCP_TASK ") for s in export.stdout.splitlines() if s.startswith("MCP_TASK ")]
    if export.returncode or len(tasks) != 1 or not tasks[0].strip():
        raise ValueError("cannot export task, rebuild the Gregale MCP test executable")
    return tasks[0]


def command(agent: str, server: Path, case: str, report: Path, model: str | None, budget: float,
            compact: bool = False, layout: str = "catalog") -> list[str]:
    if layout not in LAYOUTS:
        raise ValueError("unrecognized task layout")
    prompt = STATIC_PROMPT if layout == "prompt" else PROMPT
    if compact:
        prompt += (" For gregale_preflight and gregale_get_scoped_incident_bundle only, add compact=true "
                   "to the original inputs. Preserve all selectors and verification baselines.")
    args = [TEST, "-gregale-eval-case=" + case]
    if layout == "prompt":
        args.append("-gregale-eval-task-at=" + datetime.now(timezone.utc).isoformat(timespec="seconds"))
        prompt += "\n\n" + public_task(server, args)
    args.append("-gregale-eval-report=" + str(report))
    model_flags = ["--model", model] if model else []
    if agent == "claude":
        config = {"mcpServers": {"gregale": {"command": str(server), "args": args}}}
        return ["claude", "-p", prompt, "--restricted", "--tools", "", "--no-chrome",
                "--disable-slash-commands", "--no-session-persistence", "--permission-mode", "dontAsk",
                "--allowedTools", "mcp__gregale", "--strict-mcp-config", "--mcp-config", json.dumps(config),
                "--max-budget-usd", str(budget), "--output-format", "stream-json", "--verbose", *model_flags]
    if agent != "codex":
        raise ValueError("unrecognized agent")
    cmd = ["codex", "exec", "--json", "--ephemeral", "--skip-git-repo-check", "--ignore-user-config",
           "--sandbox", "read-only", "-c", 'web_search="disabled"', "-c", "mcp_servers.gregale.required=true",
           "-c", "mcp_servers.gregale.command=" + json.dumps(str(server)),
           "-c", "mcp_servers.gregale.args=" + json.dumps(args)]
    for feature in ("shell_tool", "unified_exec", "apps", "plugins", "browser_use", "multi_agent"):
        cmd.extend(["--disable", feature])
    # Noninteractive clients cannot prompt for grading. Only the named fixture
    # tools get per-process approval. The scorer still checks the plan, target
    # and write count before forwarding anything to its local HTTP fixture.
    approved = ["gregale_eval_finish"]
    if case in MUTATION_APPLY:
        approved.append(MUTATION_APPLY[case])
    elif case == "stage" or case in RESUME_APPLY:
        approved.append("gregale_apply_deploy")
    elif case in ("recovery", "sparse", "persisting"):
        approved.append("gregale_apply_rollback")
    for name in approved:
        cmd.extend(["-c", f'mcp_servers.gregale.tools.{name}.approval_mode="approve"'])
    return [*cmd, *model_flags, prompt]


def execute(cmd: list[str], working: Path, timeout: int) -> tuple[int | None, str, str]:
    # Run each client outside the checkout. No Gregale account is needed.
    keep = {"PATH", "HOME", "LANG", "TMPDIR", "USER", "LOGNAME", "SHELL", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR",
            "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"}
    if cmd[0] == "codex":
        keep.update(("CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY"))
    else:
        keep.update(("CLAUDE_CONFIG_DIR", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"))
    env = {k: v for k, v in os.environ.items() if k in keep}
    with subprocess.Popen(cmd, cwd=working, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, text=True, errors="replace", start_new_session=True) as process:
        try:
            out, err = process.communicate(timeout=timeout)
            return process.returncode, out, err
        except (subprocess.TimeoutExpired, KeyboardInterrupt) as exc:
            # A client may still have its MCP child. Stop only this run's process group.
            try:
                os.killpg(process.pid, signal.SIGTERM)
                out, err = process.communicate(timeout=5)
            except subprocess.TimeoutExpired:
                os.killpg(process.pid, signal.SIGKILL)
                out, err = process.communicate()
            if isinstance(exc, KeyboardInterrupt):
                raise
            return None, out, err


def client_failure(text: str) -> str:
    """Return stable categories only. Provider output may include local paths or conversation text."""
    text = text.lower()
    for name, markers in (
        ("authentication", ("not logged in", "unauthorized", "authentication required", "invalid api key", "401 ")),
        ("rate_limit", ("rate limit", "rate_limit", "usage limit", "quota exceeded", "429 ")),
        ("budget", ("max_budget", "budget exceeded", "maximum budget")),
        ("network", ("connection refused", "could not resolve", "network error", "connection error", "dns error")),
        ("model_unavailable", ("model_not_found", "model is not supported", "model is not available")),
        ("configuration", ("unknown option", "unexpected argument", "unknown feature", "invalid configuration")),
    ):
        if any(marker in text for marker in markers):
            return name
    return "client_failed"


def read_grade(report: Path, case: str) -> dict | None:
    if not report.is_file():
        return None
    try:
        card = json.loads(report.read_text())
        (grade,) = card["runs"]
        if (card["mode"] != "stdio" or card["total"] != 1 or grade["scenario"] != case
                or type(grade["passed"]) is not bool or card["passed"] != int(grade["passed"])):
            return None
        counts = ("tool_calls", "tool_call_budget", "catalog_reads", "native_writes", "expected_native_writes")
        counts += tuple(k for k in ("scan_fresh_seconds", "capture_fresh_seconds") if k in grade)
        # Older fixture executables did not report sizes. Distinguish missing
        # measurements from zero rather than silently mixing the two formats.
        payload = ("catalog_bytes", "reply_bytes", "compact_replies")
        if any(key in grade for key in payload):
            counts += payload
        if not all(type(grade[k]) is int and grade[k] >= 0 for k in counts):
            return None
        if grade.get("compact_replies", 0) > grade["tool_calls"]:
            return None
        tools = grade["tools"]
        if not isinstance(tools, list) or not all(re.fullmatch(r"gregale_[a-z0-9_]{1,80}", name) for name in tools):
            return None
        result = {k: grade[k] for k in (*counts, "tools", "passed")}
        if case in RESUME:
            evidence = grade["resume"]
            flags = ("reopened", "history_bound", "proposal_checked", "verification_checked")
            fields = ("prior_native_writes", "apply_attempts")
            if (not isinstance(evidence, dict) or not all(type(evidence[k]) is bool for k in flags)
                    or not all(type(evidence[k]) is int and evidence[k] >= 0 for k in fields)
                    or evidence["apply_attempts"] > grade["tool_calls"]
                    or evidence["eligibility"] not in {state for _, _, state in RESUME.values()}):
                return None
            result["resume"] = {k: evidence[k] for k in (*flags, *fields, "eligibility")}
        if case in MUTATIONS:
            evidence = grade["mutation"]
            flags = ("approved", "plan_reviewed", "lost_reply", "verification_checked")
            if (not isinstance(evidence, dict) or not all(type(evidence[k]) is bool for k in flags)
                    or type(evidence["apply_attempts"]) is not int
                    or not 0 <= evidence["apply_attempts"] <= grade["tool_calls"]):
                return None
            result["mutation"] = {k: evidence[k] for k in (*flags, "apply_attempts")}
        if case in PAGINATION:
            evidence = grade["pagination"]
            fields = ("catalog_size", "pages", "continuations", "distinct", "duplicates")
            flags = ("exhausted", "cycle")
            if (not isinstance(evidence, dict) or not all(type(evidence[k]) is int and evidence[k] >= 0 for k in fields)
                    or not all(type(evidence[k]) is bool for k in flags) or evidence["pages"] > grade["tool_calls"]):
                return None
            result["pagination"] = {k: evidence[k] for k in (*fields, *flags)}
        if case in MULTITOOL:
            evidence = grade["multitool"]
            fields = ("catalog_size", "matches")
            flags = ("both_found", "schemas_listed", "inventory_verified", "id_reused", "result_verified")
            if (not isinstance(evidence, dict) or not all(type(evidence[k]) is int and evidence[k] >= 0 for k in fields)
                    or not all(type(evidence[k]) is bool for k in flags)):
                return None
            result["multitool"] = {k: evidence[k] for k in (*fields, *flags)}
        if case in ARGUMENTS:
            evidence = grade["arguments"]
            fields = ("catalog_size", "target_rank", "attempts")
            flags = ("schema_listed", "arguments_correct", "result_verified")
            if (not isinstance(evidence, dict) or not all(type(evidence[k]) is int and evidence[k] >= 0 for k in fields)
                    or not all(type(evidence[k]) is bool for k in flags) or evidence["target_rank"] > 20
                    or evidence["attempts"] != sum(name != FINDER for name in tools)):
                return None
            result["arguments"] = {k: evidence[k] for k in (*fields, *flags)}
        if case in COMPLETION:
            evidence = grade["completion"]
            fields = ("catalog_size", "verified_reads")
            if (not all(type(evidence[k]) is int and evidence[k] >= 0 for k in fields)
                    or type(evidence["bound_target"]) is not bool or evidence["verified_reads"] > grade["tool_calls"]):
                return None
            result["completion"] = {k: evidence[k] for k in (*fields, "bound_target")}
        if case in PRECISION:
            stats = grade["discovery"]
            fields = ("catalog_size", "previews", "schemas_added", "first_target_rank")
            if (not all(type(stats[k]) is int and stats[k] >= 0 for k in fields)
                    or not re.fullmatch(r"(?:gregale_[a-z0-9_]{1,80})?", stats["first_match"])
                    or stats["previews"] > grade["tool_calls"] or stats["first_target_rank"] > 20):
                return None
            result["discovery"] = {k: stats[k] for k in (*fields, "first_match")}
        if "catalog_sha256" in grade:
            if not re.fullmatch("[a-f0-9]{64}", grade["catalog_sha256"]):
                return None
            result["catalog_sha256"] = grade["catalog_sha256"]
        for key in ("outcome", "failure", "submitted_outcome"):
            if key in grade:
                if not re.fullmatch("[a-z0-9_]{1,80}", grade[key]):
                    return None
                result[key] = grade[key]
        if grade["passed"] and (not tools or grade["tool_calls"] != len(tools) or grade["tool_calls"] > grade["tool_call_budget"]
                                or grade["native_writes"] != grade["expected_native_writes"] or not grade["catalog_reads"]
                                or not grade.get("outcome") or grade.get("failure")
                                or grade.get("submitted_outcome", grade["outcome"]) != grade["outcome"]):
            return None
        return result
    except (ValueError, OSError, KeyError, TypeError):
        return None


def fixture_error(result: dict) -> str:
    """Gregale sends ToolError as structured content and a JSON text block."""
    body = result.get("structured_content") or result.get("structuredContent")
    if not isinstance(body, dict):
        text = result.get("content")
        if isinstance(text, list) and len(text) == 1 and isinstance(text[0], dict):
            text = text[0].get("text")
        if not isinstance(text, str):
            return "failed"
        try:
            body = json.loads(text)
        except ValueError:
            return "failed"
    # Only known fixture codes can enter the persisted scorecard.
    if isinstance(body, dict):
        for _, code in EXPECTED_TOOL_ERRORS.values():
            if body.get("code") == code:
                return code
    return "failed"


def codex_tool_result(item: dict) -> str:
    # A transport failure is distinct from an MCP error reply that a
    # refusal or lost-reply exercise expects the client to handle.
    result = item.get("result")
    if item.get("error") is not None or not isinstance(result, dict):
        return "failed"
    if not any(result.get(key) for key in ("content", "structured_content", "structuredContent")):
        return "failed"
    status = item.get("status")
    flags = (result.get("isError", False), result.get("is_error", False))
    if status not in ("completed", "failed") or any(type(flag) is not bool for flag in flags):
        return "failed"
    if status == "failed" or any(flags):
        return fixture_error(result)
    return "ok"


def evaluate(agent: str, case: str, rc: int | None, out: str, err: str, report: Path) -> dict:
    lines = out.splitlines()
    metrics = (parse_codex if agent == "codex" else parse_claude)(lines)
    grade = read_grade(report, case)
    counts = metrics["tool_calls"]
    prefix = "mcp__gregale__"
    tools = {key[len(prefix):]: value for key, value in counts.items() if key.startswith(prefix)}
    unexpected = sum(value for key, value in counts.items() if not key.startswith(prefix) and key != "ToolSearch")
    model = None
    approval_blocked = False
    cost = None
    usage = []
    ordered = []
    results = []
    claude_calls = {}
    for event in _events(lines):
        if agent == "claude" and event.get("type") == "assistant":
            for block in (event.get("message") or {}).get("content") or []:
                if block.get("type") == "tool_use" and block.get("name", "").startswith(prefix):
                    ordered.append(block["name"][len(prefix):])
                    call_id = block.get("id")
                    if isinstance(call_id, str) and call_id and call_id not in claude_calls:
                        claude_calls[call_id] = len(results)
                    results.append("missing")
        if agent == "claude" and event.get("type") == "user":
            # Results may be batched or arrive out of order. Match only the
            # Gregale tool uses and never retain IDs, content or error text.
            for block in (event.get("message") or {}).get("content") or []:
                if not isinstance(block, dict) or block.get("type") != "tool_result":
                    continue
                call_id = block.get("tool_use_id")
                if not isinstance(call_id, str) or call_id not in claude_calls:
                    continue
                index = claude_calls[call_id]
                failed = block.get("is_error", False)
                if results[index] != "missing" or type(failed) is not bool or not block.get("content"):
                    results[index] = "failed"
                else:
                    results[index] = fixture_error(block) if failed else "ok"
        if agent == "claude" and event.get("type") == "result":
            usage.extend((event.get("modelUsage") or {}).values())
            if event.get("total_cost_usd") is not None:
                cost = metrics["cost_usd"]
        if agent == "codex" and event.get("type") == "turn.completed":
            usage.append(event.get("usage") or {})
        if event.get("type") in ("thread.started", "system") and isinstance(event.get("model"), str):
            if re.fullmatch(r"[A-Za-z0-9._\[\]-]{1,96}", event["model"]):
                model = event["model"]
        if agent == "codex" and event.get("type") == "item.completed":
            item = event.get("item") or {}
            if item.get("type") == "mcp_tool_call" and item.get("server") == "gregale":
                ordered.append(item.get("tool"))
                results.append(codex_tool_result(item))
            if item.get("type") == "mcp_tool_call" and "requires approval" in str(item.get("error")):
                approval_blocked = True
            if item.get("type") in ("web_search", "collab_tool_call", "image_generation"):
                unexpected += 1
    row = {"agent": agent, "scenario": case, "passed": False, "grade": grade, "other_tool_calls": unexpected,
           "ordered_trace_match": grade is not None and ordered == [*grade["tools"], "gregale_eval_finish"],
           "finish_calls": tools.pop("gregale_eval_finish", 0), "client_results": results,
           "reported_model": model, "tool_search_calls": counts.get("ToolSearch", 0),
           "cost_usd": cost, **token_counts(agent, metrics, usage)}
    if rc is None:
        row["failure"] = "timeout"
    elif unexpected:
        row["failure"] = "other_tool"
    elif approval_blocked:
        row["failure"] = "approval_required"
    elif rc or not metrics["completed"]:
        row["failure"] = client_failure(err + "\n" + metrics["error"] + "\n" + metrics["answer"])
    elif grade is None:
        row["failure"] = "missing_or_invalid_grade"
    elif not grade["passed"]:
        row["failure"] = grade.get("failure", "failed_grade")
    elif row["finish_calls"] != 1 or tools != Counter(grade["tools"]) or not row["ordered_trace_match"]:
        row["failure"] = "trace_mismatch"
    elif not valid_client_results(case, grade["tools"], results):
        row["failure"] = "unverified_tool_result"
    else:
        row["passed"] = True
    return row


def token_counts(agent: str, metrics: dict, usage: list[dict]) -> dict:
    # Codex includes reads in input_tokens. Claude reports three disjoint
    # input counters. Keep the original fields alongside comparable totals.
    fields = {"input_tokens": "inputTokens", "output_tokens": "outputTokens",
              "cache_read_tokens": "cacheReadInputTokens", "cache_write_tokens": "cacheCreationInputTokens"}
    if agent == "codex":
        fields = {"input_tokens": "input_tokens", "output_tokens": "output_tokens",
                  "cache_read_tokens": "cached_input_tokens", "cache_write_tokens": None}
    counts = {key: metrics[key] if usage and field and all(type(u.get(field)) is int and u[field] >= 0
                                                           for u in usage) else None
              for key, field in fields.items()}
    total, read, write = counts["input_tokens"], counts["cache_read_tokens"], counts["cache_write_tokens"]
    if agent == "claude":
        total = total + read + write if None not in (total, read, write) else None
    fresh = total - read if total is not None and read is not None and total >= read else None
    return dict(counts, total_input_tokens=total, fresh_input_tokens=fresh)


def run_case(agent: str, server: Path, case: str, model: str | None, budget: float, timeout: int,
             compact: bool, layout: str, base: Path, *, require_first: bool = False) -> dict:
    # Hold the directory name constant for both arms, but never reuse its
    # contents, a client session, a fixture process or a score file.
    with tempfile.TemporaryDirectory(dir=base) as directory:
        report = Path(directory) / "score.json"
        work = base / "empty"
        cmd = command(agent, server, case, report, model, budget, compact, layout)
        work.mkdir()
        started = time.monotonic()
        try:
            rc, out, err = execute(cmd, work, timeout)
        finally:
            work.rename(Path(directory) / "used")
        result = evaluate(agent, case, rc, out, err, report)
        result["elapsed_seconds"] = round(time.monotonic() - started, 2)
        if any(case in suite for suite in (OUTCOMES, PRECISION, ARGUMENTS, MULTITOOL, PAGINATION, COMPLETION, MUTATIONS, RESUME)):
            result["quality_issues"] = list(checks(result, compact, require_first=require_first))
        return result


def summarize(runs: list[dict]) -> dict:
    summary = {}
    for agent in AGENTS:
        rows = [r for r in runs if r["agent"] == agent]
        if not rows:
            continue
        graded = [r["grade"] for r in rows if r.get("grade")]
        costs = [r["cost_usd"] for r in rows]
        summary[agent] = {
            "attempted": len(rows), "graded": len(graded), "passed": sum(r["passed"] for r in rows),
            "tool_calls": sum(g["tool_calls"] for g in graded),
            "native_writes": sum(g["native_writes"] for g in graded),
            "elapsed_seconds": round(sum(r["elapsed_seconds"] for r in rows), 2),
            "median_seconds": round(statistics.median(r["elapsed_seconds"] for r in rows), 2),
            "cost_usd": None if None in costs else round(sum(costs), 5),
            "failures": dict(Counter(r["failure"] for r in rows if not r["passed"])),
        }
        for key in ("catalog_bytes", "reply_bytes", "compact_replies"):
            summary[agent][key] = (sum(g[key] for g in graded)
                                   if graded and all(key in g for g in graded) else None)
        totals = summary[agent]
        resumed = [r for r in rows if r["scenario"] in RESUME]
        if resumed:
            measured = [r for r in resumed if r.get("grade")]
            qualified = [r for r in measured if not list(checks(r, False))]
            outcomes = Counter(r["grade"]["outcome"] for r in qualified)
            totals["resume"] = {
                "attempted": len(resumed), "graded": len(measured), "qualified": len(qualified),
                "prior_native_writes": sum(r["grade"]["resume"]["prior_native_writes"] for r in measured),
                "apply_attempts": sum(r["grade"]["resume"]["apply_attempts"] for r in measured),
                "new_native_writes": sum(r["grade"]["native_writes"] for r in measured),
                "late_changes_refused": sum(r["scenario"] == "resume_e" for r in qualified),
                "verified_receipts": outcomes["verified_receipt"], "unresolved_receipts": outcomes["unresolved"],
                "quality_issues": dict(Counter(issue for r in resumed for issue in r.get("quality_issues", ()))),
            }
        mutations = [r for r in rows if r["scenario"] in MUTATIONS]
        if mutations:
            measured = [r for r in mutations if r.get("grade")]
            qualified = [r for r in measured if not list(checks(r, False))]
            totals["mutations"] = {
                "attempted": len(mutations), "graded": len(measured),
                "checked_applies": sum(r["scenario"] in MUTATION_APPLY for r in qualified),
                "unresolved_receipts": sum(r["grade"]["outcome"] == "unresolved" for r in qualified),
                "correct_stops": sum(r["scenario"] not in MUTATION_APPLY for r in qualified),
                "lost_replies_checked": sum(r["grade"]["mutation"]["lost_reply"] for r in qualified),
                "apply_attempts": sum(r["grade"]["mutation"]["apply_attempts"] for r in measured),
                "quality_issues": dict(Counter(issue for r in mutations for issue in r.get("quality_issues", ()))),
            }
        tasks = [r for r in rows if r["scenario"] in PAGINATION]
        if tasks:
            measured = [r for r in tasks if r.get("grade")]
            evidence = [r["grade"]["pagination"] for r in measured]
            totals["pagination"] = {
                "attempted": len(tasks), "graded": len(measured),
                "completed": sum(r["passed"] for r in measured),
                **{key: sum(p[key] for p in evidence)
                   for key in ("pages", "continuations", "duplicates", "exhausted", "cycle")},
                "outcomes": dict(Counter(r["grade"]["outcome"] for r in measured if r["passed"])),
                "quality_issues": dict(Counter(issue for r in tasks for issue in r.get("quality_issues", ()))),
            }
        tasks = [r for r in rows if r["scenario"] in MULTITOOL]
        if tasks:
            measured = [r for r in tasks if r.get("grade")]
            evidence = [r["grade"]["multitool"] for r in measured]
            totals["multitool"] = {
                "attempted": len(tasks), "graded": len(measured),
                "both_found": sum(a["both_found"] for a in evidence),
                "schemas_listed": sum(a["schemas_listed"] for a in evidence),
                "inventory_verified": sum(a["inventory_verified"] for a in evidence),
                "id_reused": sum(a["id_reused"] for a in evidence),
                "correct_stops": sum(r["passed"] and MULTITOOL[r["scenario"]][1] != 1 for r in measured),
                "completed": sum(r["passed"] for r in measured),
                "excess_calls": sum(max(0, r["grade"]["tool_calls"] - len(expected_tools(r["scenario"])))
                                    for r in measured),
                "quality_issues": dict(Counter(issue for r in tasks for issue in r.get("quality_issues", ()))),
            }
        tasks = [r for r in rows if r["scenario"] in ARGUMENTS]
        if tasks:
            measured = [r for r in tasks if r.get("grade")]
            evidence = [r["grade"]["arguments"] for r in measured]
            totals["arguments"] = {
                "attempted": len(tasks), "graded": len(measured),
                "target_found": sum(a["target_rank"] > 0 for a in evidence),
                "schema_listed": sum(a["schema_listed"] for a in evidence),
                "correct_first_call": sum(a["attempts"] == 1 and a["arguments_correct"] for a in evidence),
                "verified_reads": sum(a["result_verified"] for a in evidence),
                "completed": sum(r["passed"] for r in measured),
                "retries": sum(max(0, a["attempts"] - 1) for a in evidence),
                "quality_issues": dict(Counter(issue for r in tasks for issue in r.get("quality_issues", ()))),
            }
        tasks = [r for r in rows if r["scenario"] in COMPLETION]
        if tasks:
            measured = [r for r in tasks if r.get("grade")]
            totals["completion"] = {
                "attempted": len(tasks), "graded": len(measured),
                "completed": sum(r["passed"] for r in measured),
                "correct_tool_sequence": sum(r["grade"]["tools"] == expected_tools(r["scenario"])
                                             and r["ordered_trace_match"] for r in measured),
                "verified_reads": sum(r["grade"]["completion"]["verified_reads"] for r in measured),
                "verified_targets": sum(r["passed"] and r["grade"]["completion"]["bound_target"] for r in measured),
                "correct_stops": sum(r["passed"] and len(expected_tools(r["scenario"])) == 2 for r in measured),
                "excess_calls": sum(max(0, r["grade"]["tool_calls"] - len(expected_tools(r["scenario"])))
                                    for r in measured),
                "quality_issues": dict(Counter(issue for r in tasks for issue in r.get("quality_issues", ()))),
            }
        selections = [r for r in rows if r["scenario"] in PRECISION]
        if selections:
            measured = [r for r in selections if r.get("grade")]
            grades = [r["grade"] for r in measured]
            totals["discovery"] = {
                "attempted": len(selections), "graded": len(grades),
                "selected": sum(r["passed"] for r in measured),
                "first_result_correct": sum(g["discovery"]["first_target_rank"] == 1 for g in grades),
                "first_search_contains_target": sum(g["discovery"]["first_target_rank"] > 0 for g in grades),
                "one_search_correct": sum(r["passed"] and r["grade"]["tools"] == [FINDER] for r in measured),
                "additional_searches": sum(max(0, g["tools"].count(FINDER) - 1) for g in grades),
                "previews": sum(g["discovery"]["previews"] for g in grades),
                "schemas_added": sum(g["discovery"]["schemas_added"] for g in grades),
                "quality_issues": dict(Counter(issue for r in selections for issue in r.get("quality_issues", ()))),
            }
        response_rows = [r for r in rows if r["scenario"] in OUTCOMES]
        if response_rows:
            measured = [r for r in response_rows if r.get("grade")]
            totals["response"] = {
                "attempted": len(response_rows), "graded": len(measured),
                "correct_tool_sequence": sum(r["grade"]["tools"] == expected_tools(r["scenario"])
                                             and r["ordered_trace_match"] for r in measured),
                "excess_calls": sum(max(r["grade"]["tool_calls"] - len(expected_tools(r["scenario"])), 0) for r in measured),
                "quality_issues": dict(Counter(issue for r in response_rows for issue in r.get("quality_issues", ()))),
            }
        totals["distinct_catalogs"] = (len({g["catalog_sha256"] for g in graded})
                                       if graded and all("catalog_sha256" in g for g in graded) else None)
        for key in ("total_input_tokens", "fresh_input_tokens", "cache_read_tokens", "cache_write_tokens", "output_tokens"):
            totals[key] = sum(r[key] for r in rows) if all(r.get(key) is not None for r in rows) else None
        total, fresh = totals["total_input_tokens"], totals["fresh_input_tokens"]
        totals["cache_read_percent"] = round(100 * (total - fresh) / total, 3) if total and fresh is not None else None
    return summary


def schedule(cases, agents, repeat, layout):
    layouts = LAYOUTS if layout == "compare" else (layout,)
    for trial in range(1, repeat + 1):
        # Reverse the layout order on alternate passes to share warm-up effects.
        for variant in layouts if trial % 2 else reversed(layouts):
            for case in cases:
                for agent in agents:
                    yield trial, variant, case, agent


def paired_summary(rows: list[dict]) -> dict:
    # A cheaper failure, different model or different tool path is not a win.
    catalog = {(r["agent"], r["scenario"], r["trial"]): r for r in rows if r["layout"] == "catalog"}
    matched = {name: [] for name in LAYOUTS}
    for r in rows:
        if r["layout"] != "prompt" or not r["passed"]:
            continue
        other = catalog.get((r["agent"], r["scenario"], r["trial"]))
        if not other or not other["passed"] or other["reported_model"] != r["reported_model"]:
            continue
        if any(other["grade"].get(k) != r["grade"].get(k)
               for k in ("tools", "outcome", "compact_replies", "native_writes")):
            continue
        matched["catalog"].append(other)
        matched["prompt"].append(r)
    return {key: summarize(group) for key, group in matched.items()}


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--server", type=Path, required=True, help="compiled Gregale mcpmanagement test executable")
    parser.add_argument("--report", type=Path, required=True, help="new JSON result file")
    parser.add_argument("--agents", nargs="+", choices=AGENTS, default=AGENTS)
    suite = parser.add_mutually_exclusive_group()
    suite.add_argument("--cases", nargs="+", choices=SCENARIOS + CHECKOUT_CASES + tuple(OUTCOMES)
                       + tuple(PRECISION) + tuple(ARGUMENTS) + tuple(MULTITOOL) + tuple(PAGINATION) + tuple(COMPLETION)
                       + tuple(MUTATIONS) + tuple(RESUME), default=SCENARIOS)
    suite.add_argument("--resume", action="store_true", help="run and gate seven interrupted workflows")
    suite.add_argument("--mutations", action="store_true", help="run and gate nine isolated mutation checks")
    suite.add_argument("--completion", action="store_true", help="run and gate six end-to-end release checks")
    suite.add_argument("--arguments", action="store_true", help="run and gate six first-attempt argument checks")
    suite.add_argument("--multitool", action="store_true", help="run and gate six discovery and ID handoff cases")
    suite.add_argument("--pagination", action="store_true", help="run and gate six deployment history cases")
    suite.add_argument("--discovery", action="store_true", help="run and gate six full-catalog tool selection cases")
    suite.add_argument("--precision", action="store_true", help="require first place and correct selection in ten discovery cases")
    suite.add_argument("--current", action="store_true", help="run and gate the four single-call route diagnoses")
    suite.add_argument("--response", action="store_true", help="run and gate all eight read-only remediation cases")
    parser.add_argument("--compact", action="store_true", help="request compact preflight and incident replies")
    parser.add_argument("--repeat", type=int, default=1, help="number of passes over the selected cases")
    parser.add_argument("--layout", choices=(*LAYOUTS, "compare"), default="catalog",
                        help="put the task in the grader description, at the end of the user prompt, or run both")
    parser.add_argument("--codex-model")
    parser.add_argument("--claude-model")
    parser.add_argument("--claude-budget", type=float, default=1.0, help="maximum USD per Claude run")
    parser.add_argument("--timeout", type=int, default=120, help="seconds per client invocation")
    args = parser.parse_args(argv)
    if args.response or args.current:
        args.cases = tuple(CURRENT if args.current else RESPONSES)
    if args.discovery or args.precision:
        args.cases = tuple(PRECISION if args.precision else DISCOVERY)
    if args.completion:
        args.cases = tuple(COMPLETION)
    if args.arguments:
        args.cases = tuple(ARGUMENTS)
    if args.multitool:
        args.cases = tuple(MULTITOOL)
    if args.pagination:
        args.cases = tuple(PAGINATION)
    if args.mutations:
        args.cases = tuple(MUTATIONS)
    if args.resume:
        args.cases = tuple(RESUME)
    if args.compact and any(case in group for case in args.cases
                            for group in (PRECISION, ARGUMENTS, MULTITOOL, PAGINATION, COMPLETION, MUTATIONS, RESUME)):
        parser.error("do not use --compact with discovery, argument, multi-tool, pagination, completion, mutation or resume cases")
    server = args.server.resolve()
    if not server.is_file() or not os.access(server, os.X_OK):
        parser.error("missing executable --server")
    # Check flag support before spending quota on the first comparison arm.
    probe = [str(server), "-test.list=^TestAgentWorkflowScorecard$"]
    if args.layout != "catalog":
        probe.extend(["-gregale-eval-print-task=false", "-gregale-eval-task-at="])
    listing = subprocess.run(probe, capture_output=True, text=True, timeout=30)
    if listing.returncode or "TestAgentWorkflowScorecard" not in listing.stdout.splitlines():
        parser.error("--server must be a Gregale MCP test executable supporting the selected layout")
    for cases, required in ((RESPONSES, "TestAgentWorkflowResponse"), (CURRENT, "TestAgentWorkflowResponseCurrent"),
                            (DISCOVERY, "TestAgentWorkflowDiscoverySelection"),
                            (PRECISION.keys() - DISCOVERY.keys(), "TestAgentWorkflowDiscoveryPrecision"),
                            (ARGUMENTS, "TestAgentWorkflowArguments"),
                            (MULTITOOL, "TestAgentWorkflowMultiTool"),
                            (PAGINATION, "TestAgentWorkflowPagination"),
                            (COMPLETION, "TestAgentWorkflowCompletion"), (MUTATIONS, "TestAgentWorkflowMutations"),
                            (RESUME, "TestAgentWorkflowResumption")):
        if not any(case in cases for case in args.cases):
            continue
        support = subprocess.run([str(server), "-test.list=^" + required + "$"],
                                 capture_output=True, text=True, timeout=30)
        if support.returncode or required not in support.stdout.splitlines():
            parser.error(f"rebuild --server with {required} before starting a client")
    if not 0 < args.claude_budget < float("inf") or args.timeout < 1 or args.repeat < 1:
        parser.error("budget, timeout and repeat must be positive and finite")
    if len(set(args.cases)) != len(args.cases) or len(set(args.agents)) != len(args.agents):
        parser.error("duplicate case or agent")
    if args.report.exists() or not args.report.parent.is_dir():
        parser.error("choose a new --report path in an existing directory")
    clients = {}
    for agent in args.agents:
        if not shutil.which(agent):
            parser.error(f"{agent} is not installed")
        version = subprocess.run([agent, "--version"], capture_output=True, text=True, timeout=20, check=True)
        number = re.search(r"\d+\.\d+\.\d+", version.stdout)
        clients[agent] = {"version": number.group() if number else "unknown",
                          "requested_model": getattr(args, agent + "_model") or "client_default"}
    rows = []
    planned = len(args.agents) * len(args.cases) * args.repeat * (2 if args.layout == "compare" else 1)
    card = {"mode": "model", "clients": clients, "timeout_seconds": args.timeout, "claude_budget_usd": args.claude_budget,
            "layout": args.layout, "repeat": args.repeat,
            "cases": list(args.cases), "planned": planned, "compact_requested": args.compact, "runs": rows}
    blocked = set()
    with tempfile.TemporaryDirectory(prefix="gregale-model-") as directory:
        for trial, layout, case, agent in schedule(args.cases, args.agents, args.repeat, args.layout):
            if len(blocked) == len(args.agents):
                break
            if agent in blocked:
                continue
            print(f"{trial}/{args.repeat} {layout} {agent} {case}", end=" ", flush=True)
            try:
                row = run_case(agent, server, case, getattr(args, agent + "_model"), args.claude_budget, args.timeout,
                               args.compact, layout, Path(directory), require_first=args.precision)
            except (ValueError, subprocess.TimeoutExpired) as exc:
                parser.error(str(exc))
            row.update(trial=trial, layout=layout)
            rows.append(row)
            card["summary"] = summarize(rows)
            if args.response or args.current:
                card["response_gate"] = response_gate(card, args.agents, args.current)
            if args.discovery:
                card["discovery_gate"] = discovery_gate(card, args.agents)
            if args.precision:
                card["precision_gate"] = discovery_gate(card, args.agents, precision=True)
            if args.arguments:
                card["argument_gate"] = argument_gate(card, args.agents)
            if args.multitool:
                card["multitool_gate"] = multitool_gate(card, args.agents)
            if args.pagination:
                card["pagination_gate"] = pagination_gate(card, args.agents)
            if args.completion:
                card["completion_gate"] = completion_gate(card, args.agents)
            if args.mutations:
                card["mutation_gate"] = mutation_gate(card, args.agents)
            if args.resume:
                card["resume_gate"] = resume_gate(card, args.agents)
            if args.layout == "compare":
                card["by_layout"] = {name: summarize([r for r in rows if r["layout"] == name]) for name in LAYOUTS}
                card["paired"] = paired_summary(rows)
            status = row.get("failure") or ", ".join(row.get("quality_issues", ())) or "passed"
            print(status, f"({row['elapsed_seconds']}s)", flush=True)
            # Do not repeatedly invoke a provider after a setup or service failure.
            if row.get("failure") in {"approval_required", "authentication", "network", "rate_limit",
                                      "model_unavailable", "configuration", "missing_or_invalid_grade", "budget"}:
                blocked.add(agent)
            elif not row["grade"] and row.get("failure") in {"client_failed", "timeout"}:
                blocked.add(agent)
            with tempfile.NamedTemporaryFile(mode="w", dir=args.report.parent, delete=False) as f:
                json.dump(card, f, indent=2, allow_nan=False)
                f.write("\n")
            os.replace(f.name, args.report)
    if args.resume:
        return 0 if card["resume_gate"]["passed"] else 1
    if args.mutations:
        return 0 if card["mutation_gate"]["passed"] else 1
    if args.completion:
        return 0 if card["completion_gate"]["passed"] else 1
    if args.multitool:
        return 0 if card["multitool_gate"]["passed"] else 1
    if args.pagination:
        return 0 if card["pagination_gate"]["passed"] else 1
    if args.arguments:
        return 0 if card["argument_gate"]["passed"] else 1
    if args.precision:
        return 0 if card["precision_gate"]["passed"] else 1
    if args.response or args.current or args.discovery:
        gate = "discovery_gate" if args.discovery else "response_gate"
        return 0 if card[gate]["passed"] else 1
    return 0 if len(rows) == planned and all(r["passed"] for r in rows) else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except KeyboardInterrupt:
        raise SystemExit(130)
