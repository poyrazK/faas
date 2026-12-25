#!/usr/bin/env python3
"""Draft pull requests run no CI (docs/adr/20261029121500-light-pull-request-ci.md, amendment 4).

Every workflow with a pull_request trigger must start on ready_for_review,
or marking a pull request ready would run nothing, and every job must skip
drafts. Text-based: the runners' Python has no YAML module.
"""
import pathlib
import re
import unittest

WORKFLOWS = pathlib.Path(__file__).resolve().parents[2] / ".github/workflows"
NOT_DRAFT = "github.event.pull_request.draft != true"


def jobs(text: str) -> dict[str, str]:
    body = re.split(r"^jobs:\n", text, maxsplit=1, flags=re.M)[1]
    parts = re.split(r"^  ([\w-]+):[^\n]*\n", body, flags=re.M)
    return dict(zip(parts[1::2], parts[2::2]))


def problems(text: str) -> list[str]:
    trigger = re.search(r"^  pull_request:[^\n]*\n((?:(?:    .*|\s*#.*|\s*)\n)*)", text, re.M)
    if not trigger:
        return []
    out = []
    types = re.search(r"^    types: \[(.*)\]", trigger[1], re.M)
    if not types or "ready_for_review" not in types[1]:
        out.append("pull_request.types lacks ready_for_review")
    for name, job in jobs(text).items():
        cond = re.search(r"^    if: (.*(?:\n      .*)*)", job, re.M)
        cond = cond[1] if cond else ""
        # A skipped dependency skips the job, unless its condition overrides that.
        inherits = re.search(r"^    needs:", job, re.M) and not re.search(r"always\(\)|cancelled\(\)|failure\(\)", cond)
        if NOT_DRAFT not in cond and "github.event_name != 'pull_request' &&" not in cond and not inherits:
            out.append(f"job {name} runs on drafts; add `if: {NOT_DRAFT}`")
    return out


class DraftTest(unittest.TestCase):
    def test_every_pull_request_workflow_skips_drafts(self):
        checked = 0
        for path in sorted(WORKFLOWS.glob("*.yml")):
            text = path.read_text(encoding="utf-8")
            checked += bool(re.search(r"^  pull_request:", text, re.M))
            with self.subTest(path.name):
                self.assertEqual(problems(text), [])
        self.assertGreater(checked, 10)

    def test_finds_a_workflow_that_forgets(self):
        text = ("on:\n  pull_request:\n    paths:\n      - 'a'\n\njobs:\n  a:\n    runs-on: x\n"
                "  b:\n    needs: a\n    runs-on: x\n  c:\n    needs: a\n    if: always()\n    runs-on: x\n")
        self.assertEqual(len(problems(text)), 3)


if __name__ == "__main__":
    unittest.main()
