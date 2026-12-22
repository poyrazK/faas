"""Publish only aggregate canary evidence from a trusted, explicitly enabled job."""
import argparse
import os
import re
from uuid import UUID

from ai_gateway_dev import publish, request, required


def money(amount):
    return "n/a" if amount is None else f"${amount / 100000:.5f}"


def rate(amount):
    return "n/a" if amount is None else f"{amount:.1f}%"


def points(value):
    return "n/a" if value is None else f"{value:.2f} pp"


def quality_summary(data):
    """Render only allowlisted labels and numeric evidence, never raw traces."""
    q = data["quality_cost"]
    live = data["report"]["recommendation"]
    labels = {"keep_control": "Keep control", "suggest_candidate": "Suggest candidate",
              "inconclusive": "Inconclusive"}
    margin = data["rollout"]["config"].get("max_pass_loss_pp")
    lines = ["### AI cost per quality pass · Observation only", "",
             f"Live rule · {labels[live['action']]} · Proposed rule · {labels[q['action']]}",
             "Only the live rule controls promotion.", "",
             "| Group | Passed / assigned | Pass rate | AI cost / pass |",
             "|---|---:|---:|---:|"]
    for side in ("control", "candidate"):
        m = q[side]
        lines.append(f"| {side} | {int(m['passed'])} / {int(m['tasks'])} | "
                     f"{rate(m['pass_percent'])} | {money(m['millicents_per_pass'])} |")
    lines.extend(["", f"Pass-rate change {points(q['pass_gap_pp'])} "
                  f"(95% interval {points(q['pass_gap_lower_95_pp'])} to {points(q['pass_gap_upper_95_pp'])}).",
                  f"Maximum allowed drop {points(margin)}.",
                  f"Savings per pass {money(q['savings_millicents_per_pass'])} "
                  f"(95% interval {money(q['lower_95_millicents'])} to {money(q['upper_95_millicents'])})."])
    if q["break_even_status"] == "more_passes":
        lines.append(f"At current spend the candidate needs {int(q['passes_to_beat_control'])} passes "
                     f"to beat control ({int(q['additional_passes'])} more).")
    else:
        lines.append({
            "free_control": "Control spend is already zero.",
            "already_cheaper": "The candidate already costs less per pass.",
            "above_completions": "Beating control would require more passes than completions.",
        }.get(q["break_even_status"], "Break-even unavailable."))
    reasons = [r.replace("_", " ") for r in q["reasons"] if re.fullmatch("[a-z_]+", r)]
    if reasons:
        lines.append(" · ".join(reasons))
    return lines + [""]


def fallback_summary(data):
    """Keep the job output aggregate. Target identities stay in the dashboard."""
    lines = ["### AI fallback use by task", "",
             "The live fallback percentage counts calls. Each assigned task counts once below.",
             "A passing task with fallback does not prove the backup was necessary.", "",
             "| Group | Tasks with fallback / assigned | Passes with fallback / all passes | "
             "Primary-only passes | Unverified tasks | Unreported outcomes | Incomplete charges | Recorded backup spend |",
             "|---|---:|---:|---:|---:|---:|---:|---:|"]
    for side in ("control", "candidate"):
        arm = data["fallback_analysis"][side]
        metrics = data["report"][side]
        backup = arm["with_fallback"]
        missing = sum(int(arm[key]["unreported"]) for key in ("primary_only", "with_fallback", "unverified"))
        lines.append(
            f"| {side} | {int(backup['tasks'])} / {int(metrics['tasks'])} | "
            f"{int(backup['passed'])} / {int(metrics['quality_passed'])} | "
            f"{int(arm['primary_only']['passed'])} | {int(arm['unverified']['tasks'])} | "
            f"{missing} | {int(arm['incomplete_settlements'])} | {money(int(arm['backup_millicents']))} |")
    return lines + [""]


def summary(data, deployment):
    rollout, report = data["rollout"], data["report"]
    config = rollout["config"]
    if UUID(config["deployment_id"]) != UUID(deployment):
        raise ValueError("Wrong deployment")
    rec = report["recommendation"]
    action = {"stopped": "Stopped", "promoted": "Promoted"}.get(rollout["state"])
    if not action:
        action = "Review promotion" if rec["action"] == "suggest_candidate" else "Keep control"
    reasons = [r.replace("_", " ") for r in rec["reasons"] if re.fullmatch("[a-z_]+", r)]
    ci = config.get("ci")
    offline = f"CI run {int(ci['run'])} (operator attested)" if ci else "CI unlinked"
    if config.get("comparison_id"):
        offline += f" · comparison {UUID(config['comparison_id'])}"
    lines = [f"### AI task canary · {action}", "",
             f"Deployment {UUID(deployment)} · revision {int(rollout['revision'])}",
             f"Offline evidence · {offline}", "",
             "| Live traffic | Tasks | Completed | AI cost / completion | Quality | p95 ms | Coverage | Fallback |",
             "|---|---:|---:|---:|---:|---:|---:|---:|"]
    for arm in ("control", "candidate"):
        m = report[arm]
        latency = m["p95_completion_ms"]
        lines.append(
            f"| {arm} | {int(m['tasks'])} | {int(m['completed'])} ({rate(m['completion_percent'])}) "
            f"| {money(m['ai_millicents_per_completion'])} | {rate(m['quality_percent'])} "
            f"| {int(latency) if latency is not None else 'n/a'} | {rate(m['outcome_coverage_percent'])} "
            f"| {rate(data[arm + '_fallback_percent'])} |")
    lines.extend(["", f"Estimated savings per completion {money(rec['estimated_savings_millicents_per_completion'])} "
                  f"(95% interval {money(rec['lower_95_millicents'])} to {money(rec['upper_95_millicents'])}).",
                  " · ".join(reasons), ""])
    if os.getenv("GREGALE_AI_COST_PER_QUALITY_PASS") == "true" and data.get("quality_cost"):
        lines.extend(quality_summary(data))
    if os.getenv("GREGALE_AI_FALLBACK_ANALYSIS") == "true" and data.get("fallback_analysis"):
        lines.extend(fallback_summary(data))
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True)
    parser.add_argument("--rollout", required=True, type=UUID)
    parser.add_argument("--deployment", required=True, type=UUID)
    parser.add_argument("--post-pr", type=int)
    args = parser.parse_args()
    if os.getenv("GREGALE_AI_TASK_CANARIES") != "true" or not re.fullmatch("[a-z0-9][a-z0-9-]{0,62}", args.app):
        raise SystemExit("Task review unavailable")
    url = f"https://api.gregale.dev/v1/apps/{args.app}/ai-rollouts/{args.rollout}"
    data = request(url, "GET", required("FAAS_TOKEN"))[0]
    if UUID(data["rollout"]["id"]) != args.rollout:
        raise ValueError("Wrong rollout")
    publish(summary(data, str(args.deployment)), args.post_pr)


if __name__ == "__main__":
    main()
