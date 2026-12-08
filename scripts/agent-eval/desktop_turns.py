#!/usr/bin/env python3
"""Where an eval's turns go: classifies every tool call in agent transcripts.

  desktop_turns.py [--variant tree] [--tasks a,b] DIR...

Each DIR is a run directory holding agent.jsonl (desktop_eval.py keeps one
per run). It prints calls per run, calls by kind, how often a look follows
an act that already answered with the screen, and the calls that failed.
"""
import argparse
import collections
import json
import re
from pathlib import Path


def calls(path):
    """[tool, input, result text, is_error] for each tool call, in order."""
    pending, out = {}, []
    for line in open(path):
        try:
            ev = json.loads(line)
        except ValueError:
            continue
        content = (ev.get("message") or {}).get("content")
        if not isinstance(content, list):
            continue
        for c in content:
            if c.get("type") == "tool_use":
                rec = [c["name"].split("__")[-1], c.get("input", {}), "", False]
                pending[c["id"]] = rec
                out.append(rec)
            elif c.get("type") == "tool_result" and c.get("tool_use_id") in pending:
                rec = pending[c["tool_use_id"]]
                cont = c.get("content")
                txt = (" ".join(x.get("text", "") for x in cont if x.get("type") == "text")
                       if isinstance(cont, list) else str(cont))
                rec[2], rec[3] = txt, bool(c.get("is_error"))
    return out


def kind(tool, inp):
    """A call's kind: look:... for a screenshot, act:... for an action."""
    if tool == "gregale_screenshot_sandbox_desktop":
        return "look:screenshot" + ("+tree" if inp.get("tree") else "") + ("+zoom" if inp.get("zoom") else "")
    if tool == "gregale_act_sandbox_desktop":
        a = inp.get("action", "?")
        if a == "element":
            return "act:element:" + str(inp.get("element_action", "?"))
        return ("act:" + a + ("+tree" if inp.get("tree") else "")
                + ("-noshot" if inp.get("screenshot") is False else ""))
    return "other:" + tool + (":" + str(inp["action"]) if inp.get("action") else "")


def run_name(d, variant):
    """The task of a run directory desktop-eval-<task>-<variant>-<suffix>, or None."""
    m = re.match(r"desktop-eval-(.+)-" + re.escape(variant) + r"-[a-z0-9_]{8}$", d.name)
    return m.group(1) if m else None


def analyse(dirs, variant, tasks=None):
    per_task = collections.defaultdict(list)
    kinds, errors = collections.Counter(), collections.Counter()
    look_after_act = look_after_look = total = 0
    for d in dirs:
        task = run_name(d, variant)
        if task is None or (tasks and task not in tasks) or not (d / "agent.jsonl").is_file():
            continue
        cs = calls(d / "agent.jsonl")
        per_task[task].append(len(cs))
        prev = None
        for tool, inp, txt, err in cs:
            k = kind(tool, inp)
            kinds[k] += 1
            total += 1
            if err:
                errors[k + " | " + re.sub(r"[0-9a-f-]{36}", "ID", txt[:120])] += 1
            if prev and prev.startswith("act:") and "noshot" not in prev and k.startswith("look:"):
                look_after_act += 1
            if prev and prev.startswith("look:") and k.startswith("look:"):
                look_after_look += 1
            prev = k
    return per_task, kinds, errors, look_after_act, look_after_look, total


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--variant", default="tree")
    p.add_argument("--tasks", default="")
    p.add_argument("dirs", nargs="+", type=Path)
    o = p.parse_args()
    tasks = set(filter(None, o.tasks.split(",")))
    per_task, kinds, errors, after_act, after_look, total = analyse(sorted(o.dirs), o.variant, tasks)
    print(f"variant {o.variant}: {sum(len(v) for v in per_task.values())} runs, {total} calls")
    for t, v in sorted(per_task.items()):
        print(f"  {t:22s} calls {v}")
    print("\nby kind:")
    for k, n in kinds.most_common():
        print(f"  {n:4d} {100 * n / max(total, 1):5.1f}%  {k}")
    print(f"\nlook right after an act that answered with the screen: {after_act}; look after look: {after_look}")
    print("\nfailed calls:")
    for k, n in errors.most_common(30):
        print(f"  {n:3d} {k}")


if __name__ == "__main__":
    main()
