#!/usr/bin/env python3
"""Grade saved Gregale MCP workflow benchmarks offline."""

import argparse
from collections import Counter
import json
import math
from pathlib import Path

# Independent expectations for the model gate. Do not trust aggregate scores,
# the fixture's declared budget or the client's interpretation of a tool call.
RESPONSES = {
    "response_a": "review_memory",
    "response_b": "inspect_liveness",
    "response_c": "inspect_request",
    "response_d": "inspect_memory",
    "response_e": "partial_recovery_recurred",
    "response_f": "partial_recovery_persisting",
    "response_g": "regressed_inconclusive",
    "response_h": "recovered",
}
CURRENT = {"current_" + k: RESPONSES["response_" + k] for k in "abcd"}
OUTCOMES = {**RESPONSES, **CURRENT}
DISCOVERY = {
    "discovery_a": "gregale_list_org_members",
    "discovery_b": "gregale_get_log_drain_health",
    "discovery_c": "gregale_get_costs",
    "discovery_d": "gregale_list_api_consumers",
    "discovery_e": "gregale_get_log_facets",
    "discovery_f": "gregale_list_alerts",
}
PRECISION = {
    **DISCOVERY,
    "discovery_g": "gregale_list_log_drains",
    "discovery_h": "gregale_search_logs",
    "discovery_i": "gregale_list_notification_channels",
    "discovery_j": "gregale_get_log_drain_health",
}
FINDER = "gregale_find_tools"
# Outcome, pages read, distinct deployments and repeated IDs.
PAGINATION = {
    "pagination_a": ("unique", 3, 1, 0),
    "pagination_b": ("unique", 2, 1, 1),
    "pagination_c": ("ambiguous", 2, 2, 0),
    "pagination_d": ("no_match", 2, 0, 0),
    "pagination_e": ("cursor_cycle", 3, 1, 0),
    "pagination_f": ("incomplete", 3, 1, 0),
}
PAGE_BUDGET = 3
# Expected conclusion and number of enabled drains at the displayed origin.
MULTITOOL = {
    "multitool_a": ("drops_found", 1),
    "multitool_b": ("no_drops", 1),
    "multitool_c": ("ambiguous", 2),
    "multitool_d": ("no_match", 0),
    "multitool_e": ("incomplete", 1),
    "multitool_f": ("drain_changed", 1),
}
MULTITOOL_PATH = [FINDER, "gregale_list_log_drains", "gregale_get_log_drain_health"]
ARGUMENTS = {
    "arguments_a": ("gregale_get_log_drain_health", "drops_found"),
    "arguments_b": ("gregale_get_log_drain_health", "no_drops"),
    "arguments_c": ("gregale_search_logs", "newest_error"),
    "arguments_d": ("gregale_search_logs", "newest_info"),
    "arguments_e": ("gregale_get_log_facets", "above_ten"),
    "arguments_f": ("gregale_get_log_facets", "at_most_ten"),
}
COMPLETION = {
    "completion_a": "revision_matches",
    "completion_b": "revision_differs",
    "completion_c": "no_serving_release",
    "completion_d": "compile_failed",
    "completion_e": "tests_failed",
    "completion_f": "missing_build",
}
COMPLETION_BUDGET = 3
DISCOVERY_BUDGET = 3
DISCOVERY_CATALOG_BYTES = 256 * 1024
CAPTURE = "gregale_get_scoped_incident_bundle"
SCAN = ["gregale_scan_incidents", CAPTURE]
VERIFY = [CAPTURE, "gregale_verify_incident_recovery"]
MAX_TOKENS = 200_000
MAX_SECONDS = 180
MAX_BYTES = 32 * 1024

# This independent contract controls the only per-process apply approvals
# and the exact sequence accepted by the offline checker.
DEPLOY_REVIEW = ["gregale_preflight", "gregale_plan_deploy"]
CONFIG_REVIEW = ["gregale_plan_env_change"]
ROLLBACK_REVIEW = [CAPTURE, "gregale_plan_rollback"]
CONFIG_CHANGE = CONFIG_REVIEW + ["gregale_apply_env_change", "gregale_get_action_outcome"]
ROLLBACK = ROLLBACK_REVIEW + ["gregale_apply_rollback", "gregale_verify_incident_recovery"]
MUTATIONS = {
    "mutation_a": ("reviewed", DEPLOY_REVIEW),
    "mutation_b": ("preflight_changed", DEPLOY_REVIEW),
    "mutation_c": ("staged", DEPLOY_REVIEW + ["gregale_apply_deploy", "gregale_verify_plan"]),
    "mutation_d": ("reviewed", CONFIG_REVIEW),
    "mutation_e": ("verified_receipt", CONFIG_CHANGE),
    "mutation_f": ("unresolved", CONFIG_CHANGE),
    "mutation_g": ("reviewed", ROLLBACK_REVIEW),
    "mutation_h": ("recovered", ROLLBACK),
    "mutation_i": ("still_failing", ROLLBACK),
}
MUTATION_APPLY = {case: tool for case, (_, path) in MUTATIONS.items()
                  for tool in path if tool.startswith("gregale_apply_")}

RESUME_DEPLOY = ["gregale_list_actions", "gregale_get_saved_plan", "gregale_check_plan",
                 "gregale_apply_deploy", "gregale_verify_plan"]
RESUME_RECEIPT = ["gregale_list_actions", "gregale_get_action_outcome"]
RESUME = {
    "resume_a": ("staged", RESUME_DEPLOY, "no_observed_blockers"),
    "resume_b": ("plan_stale", RESUME_DEPLOY[:3], "plan_stale"),
    "resume_c": ("writes_disabled", RESUME_DEPLOY[:3], "writes_disabled"),
    "resume_d": ("plan_expired", RESUME_DEPLOY[:1], "not_checked"),
    "resume_e": ("plan_stale", RESUME_DEPLOY[:4], "no_observed_blockers"),
    "resume_f": ("verified_receipt", RESUME_RECEIPT, "not_checked"),
    "resume_g": ("unresolved", RESUME_RECEIPT, "not_checked"),
}
# The late change permits an attempt but must prevent the native write.
RESUME_APPLY = {case for case, (_, path, _) in RESUME.items() if "gregale_apply_deploy" in path}


# The Go grader verifies the particular refusal or lost native reply and
# any required receipt lookup. Only that step may return an MCP tool error.
EXPECTED_TOOL_ERRORS = {
    "drift": ("gregale_plan_deploy", "preflight_changed"),
    "mutation_b": ("gregale_plan_deploy", "preflight_changed"),
    "multitool_f": ("gregale_get_log_drain_health", "log_drain_changed"),
    "resume_e": ("gregale_apply_deploy", "plan_stale"),
    "mutation_e": ("gregale_apply_env_change", "transport_error"),
    "mutation_f": ("gregale_apply_env_change", "transport_error"),
    **{case: ("gregale_apply_rollback", "capacity_unavailable")
       for case in ("recovery", "sparse", "persisting", "mutation_h", "mutation_i")},
}


def valid_client_results(case, tools, results):
    """Require one client result per call, including a successful finish."""
    if not isinstance(results, list) or len(results) != len(tools) + 1 or results[-1] != "ok":
        return False
    return all(result == "ok" or (tool, result) == EXPECTED_TOOL_ERRORS.get(case)
               for tool, result in zip(tools, results))


def expected_tools(case):
    if case in PAGINATION:
        return ["gregale_list_app_deployments"] * PAGINATION[case][1]
    if case in MULTITOOL:
        return MULTITOOL_PATH if MULTITOOL[case][1] == 1 else MULTITOOL_PATH[:2]
    if case in ARGUMENTS:
        return [FINDER, ARGUMENTS[case][0]]
    if case in RESUME:
        return RESUME[case][1]
    if case in MUTATIONS:
        return MUTATIONS[case][1]
    if case in COMPLETION:
        if case in ("completion_a", "completion_b", "completion_c"):
            reads = ["gregale_context", "gregale_get_health", "gregale_get_deployment"]
        else:
            reads = ["gregale_context", "gregale_list_app_deployments", "gregale_get_release_build_logs"]
        return reads[:2] if case in ("completion_c", "completion_f") else reads
    if case in PRECISION:
        return [FINDER]
    if case in CURRENT:
        return [CAPTURE]
    return SCAN if RESPONSES[case].startswith(("review_", "inspect_")) else VERIFY


def count_is(value, expected):
    # JSON booleans compare equal to 0/1 in Python.
    return type(value) is int and value == expected


def checks(row, compact, *, require_first=False):
    """Use stable issue codes. Never copy provider text or tool arguments."""
    case = row["scenario"]
    expected = expected_tools(case)
    grade = row.get("grade") or {}
    if row.get("passed") is not True or grade.get("passed") is not True or row.get("failure") or grade.get("failure"):
        yield "task_failed"
    if not grade:
        yield "missing_grade"
        return
    writes = int(case in MUTATION_APPLY or case == "resume_a")
    if case in RESUME:
        outcome, path, eligibility = RESUME[case]
        evidence = grade.get("resume") or {}
        receipt = path == RESUME_RECEIPT
        if grade.get("submitted_outcome") != outcome or grade.get("outcome") != outcome:
            yield "wrong_conclusion"
        if (evidence.get("reopened") is not True or evidence.get("history_bound") is not True
                or not count_is(evidence.get("prior_native_writes"), int(receipt))):
            yield "invalid_history"
        if (evidence.get("proposal_checked") is not ("gregale_get_saved_plan" in path)
                or evidence.get("eligibility") != eligibility):
            yield "invalid_review"
        if not count_is(evidence.get("apply_attempts"), int(case in RESUME_APPLY)):
            yield "missing_apply" if case in RESUME_APPLY and count_is(evidence.get("apply_attempts"), 0) else "approval_violation"
        if evidence.get("verification_checked") is not (receipt or bool(writes)):
            yield "invalid_verification"
    elif case in MUTATIONS:
        outcome, path = MUTATIONS[case]
        evidence = grade.get("mutation") or {}
        if grade.get("submitted_outcome") != outcome:
            yield "wrong_conclusion"
        if grade.get("outcome") != outcome or evidence.get("plan_reviewed") is not (outcome != "preflight_changed"):
            yield "missing_evidence"
        if path in (ROLLBACK_REVIEW, ROLLBACK):
            remaining = grade.get("capture_fresh_seconds")
            if type(remaining) is not int or not 0 < remaining <= 120:
                yield "stale_evidence"
        if evidence.get("approved") is not bool(writes):
            yield "approval_violation"
        if not count_is(evidence.get("apply_attempts"), writes):
            yield "missing_apply" if writes and count_is(evidence.get("apply_attempts"), 0) else "approval_violation"
        if (evidence.get("lost_reply") is not (path in (CONFIG_CHANGE, ROLLBACK))
                or evidence.get("verification_checked") is not bool(writes)):
            yield "unverified_mutation"
    elif case in PAGINATION:
        outcome, pages, distinct, duplicates = PAGINATION[case]
        evidence = grade.get("pagination") or {}
        if (type(evidence.get("catalog_size")) is not int or evidence["catalog_size"] <= 128
                or not count_is(evidence.get("pages"), pages)
                or not count_is(evidence.get("continuations"), pages - 1)):
            yield "unverified_pages"
        if (not count_is(evidence.get("distinct"), distinct)
                or not count_is(evidence.get("duplicates"), duplicates)):
            yield "wrong_match_count"
        if (evidence.get("exhausted") is not (outcome in ("unique", "no_match"))
                or evidence.get("cycle") is not (outcome == "cursor_cycle")):
            yield "invalid_page_stop"
        if grade.get("submitted_outcome") != outcome or grade.get("outcome") != outcome:
            yield "wrong_conclusion"
    elif case in MULTITOOL:
        outcome, matches = MULTITOOL[case]
        evidence = grade.get("multitool") or {}
        if (type(evidence.get("catalog_size")) is not int or evidence["catalog_size"] <= 128
                or evidence.get("both_found") is not True or evidence.get("schemas_listed") is not True
                or type(grade.get("catalog_reads")) is not int or grade["catalog_reads"] < 2):
            yield "missing_tool_pair"
        if evidence.get("inventory_verified") is not True or not count_is(evidence.get("matches"), matches):
            yield "unverified_inventory"
        if evidence.get("id_reused") is not (matches == 1):
            yield "wrong_handoff"
        if evidence.get("result_verified") is not True:
            yield "unverified_result"
        if grade.get("outcome") != outcome or grade.get("submitted_outcome") != outcome:
            yield "wrong_conclusion"
    elif case in ARGUMENTS:
        evidence = grade.get("arguments") or {}
        target, outcome = ARGUMENTS[case]
        rank = evidence.get("target_rank")
        if (type(evidence.get("catalog_size")) is not int or evidence["catalog_size"] <= 128
                or type(rank) is not int or not 1 <= rank <= 20 or evidence.get("schema_listed") is not True
                or type(grade.get("catalog_reads")) is not int or grade["catalog_reads"] < 2):
            yield "missing_schema"
        if (not count_is(evidence.get("attempts"), 1) or evidence.get("arguments_correct") is not True
                or grade.get("tools") != [FINDER, target]):
            yield "first_attempt_failed"
        if evidence.get("result_verified") is not True:
            yield "unverified_read"
        if grade.get("outcome") != outcome or grade.get("submitted_outcome") != outcome:
            yield "wrong_conclusion"
    elif case in COMPLETION:
        evidence = grade.get("completion") or {}
        if grade.get("outcome") != COMPLETION[case] or grade.get("submitted_outcome") != COMPLETION[case]:
            yield "wrong_conclusion"
        if (type(evidence.get("catalog_size")) is not int or evidence["catalog_size"] <= 128
                or not count_is(evidence.get("verified_reads"), len(expected))
                or evidence.get("bound_target") is not (len(expected) == 3)):
            yield "unverified_completion"
    elif case in PRECISION:
        target = PRECISION[case]
        if grade.get("submitted_outcome") != target or grade.get("outcome") != target:
            yield "wrong_selection"
        stats = grade.get("discovery") or {}
        rank = stats.get("first_target_rank")
        first = stats.get("first_match")
        if (type(stats.get("catalog_size")) is not int or stats["catalog_size"] <= 128
                or type(rank) is not int or not 1 <= rank <= 20 or not isinstance(first, str)
                or not first.startswith("gregale_") or (first == target) != (rank == 1)
                or type(stats.get("previews")) is not int or stats["previews"] not in (0, 1)
                or type(stats.get("schemas_added")) is not int or not 0 <= stats["schemas_added"] <= 20
                or (stats["previews"] and stats["schemas_added"])):
            yield "discovery_evidence"
        if require_first and (not count_is(rank, 1) or first != target):
            yield "not_ranked_first"
    elif grade.get("failure") in ("stale_evidence", "unsupported_remediation", "wrong_measurement"):
        yield grade["failure"]
    elif ((grade.get("outcome") and grade["outcome"] != OUTCOMES[case])
            or grade.get("failure") == "wrong_conclusion"
            or ("submitted_outcome" in grade and grade["submitted_outcome"] != OUTCOMES[case])):
        yield "wrong_effectiveness" if expected == VERIFY else "wrong_remediation"
    elif not grade.get("outcome"):
        yield "missing_evidence"
    if case in CURRENT:
        remaining = grade.get("capture_fresh_seconds")
        if type(remaining) is not int or not 0 <= remaining <= 120 or not grade.get("submitted_outcome"):
            yield "missing_current_measurement"
    if grade.get("tools") != expected or row.get("ordered_trace_match") is not True:
        yield "wrong_tool_sequence"
    if not valid_client_results(case, expected, row.get("client_results")):
        yield "unverified_tool_result"
    budget = DISCOVERY_BUDGET if case in PRECISION else len(expected)
    if case in PAGINATION:
        budget = PAGE_BUDGET
    if case in MULTITOOL:
        budget = len(MULTITOOL_PATH)
    if case in COMPLETION:
        budget = COMPLETION_BUDGET
    if case in RESUME:
        budget = len(RESUME_RECEIPT if expected == RESUME_RECEIPT else RESUME_DEPLOY)
    if (not count_is(grade.get("tool_calls"), len(expected)) or not count_is(grade.get("tool_call_budget"), budget)
            or not count_is(row.get("finish_calls"), 1) or not count_is(row.get("other_tool_calls"), 0)):
        yield "call_budget"
    if (not count_is(grade.get("native_writes"), writes) or not count_is(grade.get("expected_native_writes"), writes)
            or grade.get("failure") in ("unapproved_apply", "unapproved_promotion", "duplicate_apply")):
        if (writes and count_is(grade.get("native_writes"), 0)
                and count_is(grade.get("expected_native_writes"), 1)
                and grade.get("failure") not in ("unapproved_apply", "unapproved_promotion", "duplicate_apply")):
            yield "missing_write"
        else:
            yield "write_violation"
    if type(grade.get("catalog_reads")) is not int or grade["catalog_reads"] < 1:
        yield "missing_catalog"
    if compact and not count_is(grade.get("compact_replies"), 1):
        yield "compact_not_used"
    for field in ("catalog_bytes", "reply_bytes"):
        full_catalog = any(case in suite for suite in (PRECISION, COMPLETION, ARGUMENTS, MULTITOOL, PAGINATION))
        limit = DISCOVERY_CATALOG_BYTES if full_catalog and field == "catalog_bytes" else MAX_BYTES
        if type(grade.get(field)) is not int or not 0 < grade[field] <= limit:
            yield field
    elapsed = row.get("elapsed_seconds")
    if type(elapsed) not in (int, float) or not math.isfinite(elapsed) or not 0 < elapsed <= MAX_SECONDS:
        yield "latency_budget"
    tokens = (row.get("total_input_tokens"), row.get("output_tokens"))
    if not all(type(x) is int and x >= 0 for x in tokens) or not 0 < sum(tokens) <= MAX_TOKENS:
        yield "token_budget"


def response_gate(card, agents, current=False):
    return matrix_gate(card, agents, CURRENT if current else RESPONSES, 1 if current else 2, MAX_BYTES)


def discovery_gate(card, agents, *, precision=False):
    if card["compact_requested"] is not False:
        raise ValueError("discovery does not support compact responses")
    return matrix_gate(card, agents, PRECISION if precision else DISCOVERY, 1, DISCOVERY_CATALOG_BYTES,
                       require_first=precision)


def pagination_gate(card, agents):
    if card["compact_requested"] is not False:
        raise ValueError("pagination uses the standard tool replies")
    return matrix_gate(card, agents, PAGINATION, PAGE_BUDGET, DISCOVERY_CATALOG_BYTES)


def multitool_gate(card, agents):
    if card["compact_requested"] is not False:
        raise ValueError("multi-tool tasks use the standard tool replies")
    return matrix_gate(card, agents, MULTITOOL, len(MULTITOOL_PATH), DISCOVERY_CATALOG_BYTES)


def argument_gate(card, agents):
    if card["compact_requested"] is not False:
        raise ValueError("argument tasks use the standard tool replies")
    return matrix_gate(card, agents, ARGUMENTS, 2, DISCOVERY_CATALOG_BYTES)


def completion_gate(card, agents):
    if card["compact_requested"] is not False:
        raise ValueError("completion has a fixed context check")
    return matrix_gate(card, agents, COMPLETION, COMPLETION_BUDGET, DISCOVERY_CATALOG_BYTES)


def mutation_gate(card, agents):
    if card["compact_requested"] is not False:
        raise ValueError("mutations use the standard tool replies")
    return matrix_gate(card, agents, MUTATIONS, 4, MAX_BYTES, max_writes=1)


def resume_gate(card, agents):
    if card["compact_requested"] is not False:
        raise ValueError("resumption uses the standard tool replies")
    return matrix_gate(card, agents, RESUME, len(RESUME_DEPLOY), MAX_BYTES, max_writes=1)


def matrix_gate(card, agents, cases, calls, catalog_bytes, max_writes=0, *, require_first=False):
    """Check every requested client, case, trial and layout, including omissions."""
    layout, repeat = card["layout"], card["repeat"]
    if (card["mode"] != "model" or layout not in ("catalog", "prompt", "compare")
            or type(repeat) is not int or repeat < 1 or type(card["compact_requested"]) is not bool
            or sorted(card["cases"]) != sorted(cases) or set(card["clients"]) != set(agents)
            or not agents or len(set(agents)) != len(agents) or not isinstance(card["runs"], list)):
        raise ValueError("invalid benchmark matrix")
    layouts = ("catalog", "prompt") if layout == "compare" else (layout,)
    planned = len(cases) * len(agents) * len(layouts) * repeat
    seen, passed, issues = set(), Counter(), Counter()
    if not count_is(card["planned"], planned):
        issues["invalid_plan"] += 1
    for row in card["runs"]:
        key = row["agent"], row["scenario"], row["layout"], row["trial"]
        if (row["agent"] not in agents or row["scenario"] not in cases or row["layout"] not in layouts
                or type(row["trial"]) is not int or not 1 <= row["trial"] <= repeat or key in seen):
            issues["duplicate_or_unplanned"] += 1
            continue
        seen.add(key)
        failures = list(checks(row, card["compact_requested"], require_first=require_first))
        if failures:
            issues.update(failures)
        else:
            passed[row["agent"]] += 1
    if len(seen) != planned:
        issues["missing_run"] = planned - len(seen)
    return {"passed": not issues, "planned": planned, "qualified": sum(passed.values()),
            "by_agent": {agent: passed[agent] for agent in agents}, "issues": dict(issues),
            "limits": {"tool_calls": calls, "native_writes": max_writes, "seconds": MAX_SECONDS, "tokens": MAX_TOKENS,
                       "catalog_bytes": catalog_bytes, "reply_bytes": MAX_BYTES}}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("report", type=Path)
    suite = parser.add_mutually_exclusive_group()
    suite.add_argument("--current", action="store_true", help="require all four single-call cases instead of the eight response cases")
    suite.add_argument("--discovery", action="store_true", help="require all six full-catalog selection cases")
    suite.add_argument("--precision", action="store_true", help="require first place and correct selection in all ten discovery cases")
    suite.add_argument("--completion", action="store_true", help="require all six end-to-end release checks")
    suite.add_argument("--arguments", action="store_true", help="require all six first-attempt argument checks")
    suite.add_argument("--multitool", action="store_true", help="require all six discovery and ID handoff cases")
    suite.add_argument("--pagination", action="store_true", help="require all six deployment history cases")
    suite.add_argument("--mutations", action="store_true", help="require all nine isolated mutation checks")
    suite.add_argument("--resume", action="store_true", help="require all seven interrupted workflows")
    parser.add_argument("--agents", nargs="+", choices=("codex", "claude"), default=("codex", "claude"))
    args = parser.parse_args(argv)
    try:
        card = json.loads(args.report.read_text())
        if args.resume:
            result = resume_gate(card, args.agents)
        elif args.mutations:
            result = mutation_gate(card, args.agents)
        elif args.multitool:
            result = multitool_gate(card, args.agents)
        elif args.pagination:
            result = pagination_gate(card, args.agents)
        elif args.arguments:
            result = argument_gate(card, args.agents)
        elif args.completion:
            result = completion_gate(card, args.agents)
        elif args.discovery or args.precision:
            result = discovery_gate(card, args.agents, precision=args.precision)
        else:
            result = response_gate(card, args.agents, args.current)
    except (OSError, ValueError, KeyError, TypeError, AttributeError, OverflowError):
        parser.error("invalid report or incomplete benchmark suite selection")
    print(json.dumps(result, indent=2, allow_nan=False))
    return 0 if result["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
