#!/usr/bin/env python3
"""ai_price_refresh.py — hand changed AI model prices to a reviewer.

ADR-994, ADR 20261027132936 amendment 5. Runs after `make ai-prices-refresh`
has regenerated the price files under pkg/outbound/aiprices. When no price
changed it restores the files (the generator always stamps the commit and
date) and exits. Otherwise it commits them to a new
`automation/ai-prices-<date>-<run id>` branch, pushes it, and opens or
comments on one tracking issue that lists the changes, with a link that opens
the pull request.

The repository's Actions token may not open pull requests, and a pull request
opened by that token would not start CI, so a person opens it from the link
(as images_lock_refresh.py does).

A wrong price lets a customer pass a cost cap or stops them early, so the
issue puts first what a reviewer should compare with the provider's own page:
prices that appeared on a known model, fell, or moved by half or more, and any
change to a known model's long-prompt price.

Usage:
  ./scripts/ci/ai_price_refresh.py [--repo-root PATH] [--dry-run]
  ./scripts/ci/ai_price_refresh.py --compare OLD_DIR NEW_DIR

--compare prints the changes and exits 1 when there are any, 0 when none.

Environment: GITHUB_REPOSITORY (required without --compare), GITHUB_RUN_ID,
and GH_TOKEN for the gh CLI. AI_PRICE_REFRESH_DATE overrides the branch date
(tests).
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys
import urllib.parse
from pathlib import Path

CATALOG_DIR = "pkg/outbound/aiprices"
NAMES = ("catalog", "long_context", "max_output", "max_input")
FILES = [f"{CATALOG_DIR}/{name}.json" for name in NAMES]
ISSUE_TITLE = "AI model prices changed"
PR_TITLE = "chore(ai-gateway): refresh the model price catalog"
BOT = ("github-actions[bot]", "41898282+github-actions[bot]@users.noreply.github.com")
# An issue body holds 65,536 characters.
MAX_ROWS = 80

Change = tuple[str, str, str, object, object]  # file, provider, model, old, new


def run(args: list[str], cwd: Path, capture: bool = False) -> str:
    result = subprocess.run(args, cwd=cwd, check=True, text=True,
                            stdout=subprocess.PIPE if capture else None)
    return result.stdout if capture else ""


def changes_between(old: dict[str, dict], new: dict[str, dict]) -> list[Change]:
    """Every model whose row was added, changed or removed, by file."""
    changes = []
    for name in NAMES:
        before, after = old[name]["providers"], new[name]["providers"]
        for provider in sorted(set(before) | set(after)):
            rows, fresh = before.get(provider, {}), after.get(provider, {})
            for model in sorted(set(rows) | set(fresh)):
                if rows.get(model) != fresh.get(model):
                    changes.append((name, provider, model, rows.get(model), fresh.get(model)))
    return changes


def needs_a_look(change: Change, priced: dict[str, dict]) -> bool:
    """A price that appeared, fell or moved by half or more, or a changed surcharge.

    priced is the old catalog's rows by provider: a new model's tier is part
    of its new price, but a tier on a model that had none is a price rise.
    """
    name, provider, model, old, new = change
    if name == "long_context":
        return old is not None or model in priced.get(provider, {})
    if name != "catalog" or old is None:
        return False
    if new is None:
        return True
    for before, after in zip(old, new):
        if not before and after:
            return True
        if before and (after is None or after < before or after * 2 >= before * 3):
            return True
    return False


def code(text: str) -> str:
    """text as a code span. Model names come from outside the repository."""
    return "`" + re.sub(r"[^A-Za-z0-9._:@/+-]", "?", text) + "`"


def describe(change: Change, fields: dict[str, list[str]]) -> str:
    name, _, _, old, new = change
    if name not in fields:
        return f"{'none' if old is None else old} → {'none' if new is None else new}"
    if old is None or new is None:
        row = new if old is None else old
        values = ", ".join(f"{field} {value}" for field, value in zip(fields[name], row) if value is not None)
        return f"{'new' if old is None else 'removed'}: {values}"
    return ", ".join(f"{field} {'none' if before is None else before} → {'none' if after is None else after}"
                     for field, before, after in zip(fields[name], old, new) if before != after)


def table(changes: list[Change], fields: dict[str, list[str]]) -> str:
    rows = [f"| {name} | {code(provider)} | {code(model)} | {describe((name, provider, model, old, new), fields)} |"
            for name, provider, model, old, new in changes[:MAX_ROWS]]
    if len(changes) > MAX_ROWS:
        rows.append(f"| | | | and {len(changes) - MAX_ROWS} more: see the branch |")
    return "| File | Provider | Model | Change |\n|---|---|---|---|\n" + "\n".join(rows) + "\n"


def issue_body(repo: str, branch: str, changes: list[Change], fields: dict[str, list[str]],
               priced: dict[str, dict]) -> str:
    query = urllib.parse.urlencode({"expand": "1", "title": PR_TITLE})
    look = [change for change in changes if needs_a_look(change, priced)]
    rest = [change for change in changes if not needs_a_look(change, priced)]
    body = (f"LiteLLM's newest list changes {len(changes)} row(s) of the AI gateway's price files. "
            f"Branch {code(branch)} carries them.\n\n"
            f"**[Open the pull request](https://github.com/{repo}/compare/main...{branch}?{query})**. "
            "Customers get the prices with the next release of apid and outboundd.\n\n"
            "Prices are US-dollar millicents (100,000 = $1), per million tokens unless the field says otherwise.\n")
    if look:
        body += ("\n**Compare these with the provider's own price page.** They are new on a known model, fell, or moved by "
                 "half or more, or the long-prompt price changed.\n\n"
                 + table(look, fields))
    if rest:
        body += "\n**Other changes**\n\n" + table(rest, fields)
    return body


def file_issue(root: Path, body: str) -> None:
    listed = run(["gh", "issue", "list", "--state", "open", "--search",
                  f"{ISSUE_TITLE} in:title", "--json", "number,title"], root, capture=True)
    existing = [i["number"] for i in json.loads(listed or "[]") if i["title"] == ISSUE_TITLE]
    if existing:
        run(["gh", "issue", "comment", str(existing[0]), "--body", body], root)
    else:
        run(["gh", "issue", "create", "--title", ISSUE_TITLE, "--label", "dependencies", "--body", body], root)


def read_dir(path: Path) -> dict[str, dict]:
    return {name: json.loads((path / f"{name}.json").read_text(encoding="utf-8")) for name in NAMES}


def compare(old_dir: Path, new_dir: Path) -> int:
    changes = changes_between(read_dir(old_dir), read_dir(new_dir))
    if not changes:
        print("ai prices: every price is current")
        return 0
    groups: dict[tuple[str, str, str], list[str]] = {}
    for name, provider, model, old, new in changes:
        kind = "new" if old is None else "removed" if new is None else "changed"
        groups.setdefault((name, provider, kind), []).append(model)
    print("ai prices: LiteLLM differs from the catalog:")
    for (name, provider, kind), models in groups.items():
        print(f"  {name} {provider}: {len(models)} {kind}: {', '.join(models[:12])}{' …' if len(models) > 12 else ''}")
    print("run `make ai-prices-refresh`, review the diff and release apid and outboundd")
    return 1


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--repo-root", type=Path, default=Path.cwd())
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--compare", nargs=2, type=Path, metavar=("OLD_DIR", "NEW_DIR"))
    args = parser.parse_args()
    if args.compare:
        return compare(*args.compare)
    root = args.repo_root
    repo = os.environ.get("GITHUB_REPOSITORY")
    if not repo:
        print("ai-prices: GITHUB_REPOSITORY is required", file=sys.stderr)
        return 2

    old = {name: json.loads(run(["git", "show", f"HEAD:{path}"], root, capture=True)) for name, path in zip(NAMES, FILES)}
    new = read_dir(root / CATALOG_DIR)
    changes = changes_between(old, new)
    if not changes:
        run(["git", "checkout", "--", *FILES], root)
        print("ai-prices: every price is current")
        return 0

    stamp = os.environ.get("AI_PRICE_REFRESH_DATE") or dt.datetime.now(dt.timezone.utc).strftime("%Y%m%d")
    branch = f"automation/ai-prices-{stamp}-{os.environ.get('GITHUB_RUN_ID', 'local')}"
    fields = {name: new[name]["fields"] for name in ("catalog", "long_context")}
    body = issue_body(repo, branch, changes, fields, old["catalog"]["providers"])
    if args.dry_run:
        print(f"ai-prices: dry run, would push {branch}\n\n{body}")
        return 0

    run(["git", "switch", "--create", branch], root)
    run(["git", "add", "--", *FILES], root)
    run(["git", "-c", f"user.name={BOT[0]}", "-c", f"user.email={BOT[1]}", "commit", "--quiet",
         "-m", PR_TITLE, "-m", f"{len(changes)} row(s) changed.\nSource: {new['catalog']['source']}"], root)
    run(["git", "push", "--quiet", "origin", branch], root)
    file_issue(root, body)
    print(f"ai-prices: pushed {branch} ({len(changes)} rows changed)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
