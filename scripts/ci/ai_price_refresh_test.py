#!/usr/bin/env python3
"""Tests for ai_price_refresh.py and the long-context tiers of gen_ai_price_catalog.py.

Run with:
  python3 scripts/ci/ai_price_refresh_test.py

The refresh tests build a temp repo with price files, a bare `origin` and a
fake `gh` that logs its arguments, generate prices from a small LiteLLM file
and run the script the way the workflow does. Pure stdlib, plain unittest.
"""
from __future__ import annotations

import json
import os
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DIR = "pkg/outbound/aiprices"


def git(cwd: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=cwd, check=True, text=True, capture_output=True).stdout


def model(provider: str, price: float, output: float, **extra: object) -> dict:
    return {"litellm_provider": provider, "mode": "chat", "input_cost_per_token": price,
            "output_cost_per_token": output, "max_input_tokens": 1000, "max_output_tokens": 100, **extra}


BASE = {
    "gpt-steady": model("openai", 1e-6, 2e-6),
    "gpt-tiered": model("openai", 5e-6, 30e-6, cache_read_input_token_cost=5e-7,
                        input_cost_per_token_above_272k_tokens=1e-5,
                        cache_read_input_token_cost_above_272k_tokens=1e-6,
                        output_cost_per_token_above_272k_tokens=45e-6,
                        input_cost_per_token_above_272k_tokens_priority=9e-5),
}


class RefreshTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.tmp)
        self.repo, self.origin = self.tmp / "repo", self.tmp / "origin.git"
        for path in (DIR, "scripts/ci"):
            (self.repo / path).mkdir(parents=True)
        for path in ("scripts/gen_ai_price_catalog.py", "scripts/ci/check_ai_price_catalog.sh",
                     "scripts/ci/ai_price_refresh.py"):
            shutil.copy(ROOT / path, self.repo / path)
        for name in ("catalog", "long_context", "max_output", "max_input"):
            (self.repo / DIR / f"{name}.json").write_text('{"providers": {}}')
        self.prices = self.tmp / "prices.json"
        bin_dir = self.tmp / "bin"
        bin_dir.mkdir()
        self.gh_log, self.issues = self.tmp / "gh.log", self.tmp / "issues.json"
        self.issues.write_text("[]")
        fake_gh = bin_dir / "gh"
        fake_gh.write_text(
            "#!/bin/sh\n"
            f"printf '%s' \"$*\" | tr '\\n' ' ' >> {self.gh_log}; echo >> {self.gh_log}\n"
            f"if [ \"$1 $2\" = 'issue list' ]; then cat {self.issues}; fi\n")
        fake_gh.chmod(fake_gh.stat().st_mode | stat.S_IEXEC)
        self.env = dict(os.environ, PATH=f"{bin_dir}:{os.environ['PATH']}", GITHUB_REPOSITORY="owner/repo",
                        GITHUB_RUN_ID="42", AI_PRICE_REFRESH_DATE="20270104", LITELLM_COMMIT="abc123",
                        LITELLM_PRICES_URL=self.prices.as_uri())
        self.assertEqual(self.generate(BASE, "--write").returncode, 0)
        git(self.tmp, "init", "--quiet", "--bare", str(self.origin))
        git(self.repo, "init", "--quiet", "-b", "main")
        git(self.repo, "add", ".")
        git(self.repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "base")
        git(self.repo, "remote", "add", "origin", str(self.origin))

    def generate(self, prices: dict, *args: str) -> subprocess.CompletedProcess:
        self.prices.write_text(json.dumps(prices))
        return subprocess.run(["bash", str(self.repo / "scripts/ci/check_ai_price_catalog.sh"), *args, str(self.repo)],
                              env=self.env, capture_output=True, text=True)

    def refresh(self, *args: str) -> subprocess.CompletedProcess:
        return subprocess.run([sys.executable, str(self.repo / "scripts/ci/ai_price_refresh.py"),
                               "--repo-root", str(self.repo), *args], env=self.env, capture_output=True, text=True)

    def gh_calls(self, start: str) -> list[str]:
        lines = self.gh_log.read_text().splitlines() if self.gh_log.exists() else []
        return [line for line in lines if line.startswith(start)]

    def tiers(self) -> dict:
        return json.loads((self.repo / DIR / "long_context.json").read_text())["providers"]

    def test_tier_comes_from_the_base_service_tier(self) -> None:
        self.assertEqual(self.tiers(), {"openai": {"gpt-tiered": [272000, 200, 150]}})

    def test_tier_of_a_delisted_model_stays_and_of_a_repriced_one_goes(self) -> None:
        self.generate({"gpt-steady": BASE["gpt-steady"]}, "--write")
        self.assertEqual(self.tiers(), {"openai": {"gpt-tiered": [272000, 200, 150]}})
        self.generate({"gpt-tiered": model("openai", 5e-6, 30e-6)}, "--write")
        self.assertEqual(self.tiers(), {})

    def test_check_reports_without_writing(self) -> None:
        same = self.generate(BASE)
        self.assertEqual(same.returncode, 0, same.stdout + same.stderr)
        changed = self.generate({**BASE, "gpt-new": model("openai", 1e-6, 2e-6)})
        self.assertEqual(changed.returncode, 1, changed.stdout + changed.stderr)
        self.assertIn("catalog openai: 1 new: gpt-new", changed.stdout)
        self.assertEqual(git(self.repo, "status", "--porcelain"), "")

    def test_fetch_failure_is_not_a_price_change(self) -> None:
        self.env["LITELLM_PRICES_URL"] = (self.tmp / "missing.json").as_uri()
        self.assertEqual(self.generate(BASE).returncode, 2)

    def test_no_change_restores_the_stamp_and_pushes_nothing(self) -> None:
        self.env["LITELLM_COMMIT"] = "def456"
        self.generate(BASE, "--write")
        self.assertNotEqual(git(self.repo, "status", "--porcelain"), "")
        result = self.refresh()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(git(self.repo, "status", "--porcelain"), "")
        self.assertEqual(git(self.origin, "branch", "--list"), "")
        self.assertEqual(self.gh_calls(""), [])

    def test_change_pushes_a_branch_and_opens_one_issue(self) -> None:
        self.env["LITELLM_COMMIT"] = "def456"
        self.generate({**BASE, "gpt-steady": model("openai", 5e-7, 2e-6),
                       "gpt-new`@octocat [x](y)": model("openai", 1e-6, 2e-6)}, "--write")
        (self.repo / "scripts" / "stray.txt").write_text("not ours\n")
        result = self.refresh()
        self.assertEqual(result.returncode, 0, result.stderr)
        branch = "automation/ai-prices-20270104-42"
        self.assertIn(branch, git(self.origin, "branch", "--list"))
        changed = git(self.origin, "show", "--name-only", "--format=", branch).split()
        self.assertEqual(changed, [f"{DIR}/{n}.json" for n in ("catalog", "long_context", "max_input", "max_output")])
        create = self.gh_calls("issue create")
        self.assertEqual(len(create), 1)
        self.assertIn(f"compare/main...{branch}", create[0])
        look, rest = create[0].split("**Other changes**")
        self.assertIn("`gpt-steady` | input 100000 → 50000", look)
        self.assertIn("new: input 100000", rest)
        # A model name from outside cannot end its code span or add a link.
        self.assertIn("`gpt-new?@octocat??x??y?`", rest)

    def test_new_surcharges_and_fees_of_a_known_model_come_first(self) -> None:
        tier = {"input_cost_per_token_above_200k_tokens": 2e-6, "output_cost_per_token_above_200k_tokens": 3e-6}
        for name, prices, want in (
            ("tier on a flat model", {"gpt-steady": model("openai", 1e-6, 2e-6, **tier)}, True),
            ("raised threshold", {"gpt-tiered": {key.replace("272k", "300k"): value
                                                 for key, value in BASE["gpt-tiered"].items()}}, True),
            ("new fee", {"gpt-steady": model("openai", 1e-6, 2e-6,
                                             search_context_cost_per_query={"search_context_size_low": 0.01})}, True),
            ("small rise", {"gpt-steady": model("openai", 1.1e-6, 2e-6)}, False),
            ("new model with a tier", {"gpt-new": model("openai", 1e-6, 2e-6, **tier)}, False),
        ):
            with self.subTest(name):
                self.generate({**BASE, **prices}, "--write")
                body = self.refresh("--dry-run").stdout
                self.assertIn("would push", body)
                self.assertEqual("Compare these with the provider" in body, want)
                git(self.repo, "checkout", "--", DIR)

    def test_change_comments_on_the_open_issue(self) -> None:
        self.issues.write_text(json.dumps([{"number": 7, "title": "AI model prices changed again"},
                                           {"number": 9, "title": "AI model prices changed"}]))
        self.generate({**BASE, "gpt-new": model("openai", 1e-6, 2e-6)}, "--write")
        self.assertEqual(self.refresh().returncode, 0)
        self.assertEqual(self.gh_calls("issue create"), [])
        self.assertEqual(len(self.gh_calls("issue comment 9 ")), 1)

    def test_dry_run_changes_nothing(self) -> None:
        self.generate({**BASE, "gpt-new": model("openai", 1e-6, 2e-6)}, "--write")
        result = self.refresh("--dry-run")
        self.assertIn("would push", result.stdout)
        self.assertEqual(git(self.origin, "branch", "--list"), "")
        self.assertEqual(self.gh_calls(""), [])


if __name__ == "__main__":
    unittest.main()
