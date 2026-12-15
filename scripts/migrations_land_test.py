import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from datetime import datetime, timezone

from migrations_land import apply_renames, plan_renames


NOW = datetime(2026, 11, 15, 14, 0, 0, tzinfo=timezone.utc)


class PlanRenamesTest(unittest.TestCase):
    def test_branch_already_last_is_left_alone(self):
        self.assertEqual(plan_renames(
            ["20261115100000100_mine.sql"],
            ["20261114000000000_theirs.sql"], NOW), {})

    def test_older_branch_migrations_move_after_main_keeping_order(self):
        got = plan_renames(
            ["20261113000000200_b.sql", "20261113000000100_a.sql"],
            ["20261114000000000_theirs.sql", "20261113000000150_mid.sql"], NOW)
        self.assertEqual(got, {
            "20261113000000100_a.sql": "20261115140000100_a.sql",
            "20261113000000200_b.sql": "20261115140000200_b.sql",
        })

    def test_many_branch_migrations_keep_seventeen_digits(self):
        got = plan_renames([f"20261113000000{i:03d}_m{i:02d}.sql" for i in range(1, 78)],
                           ["20261114000000000_x.sql"], NOW)
        # 77 migrations step by 10 so every version keeps 17 digits.
        self.assertEqual(sorted(got.values())[0], "20261115140000010_m01.sql")
        self.assertEqual(sorted(got.values())[-1], "20261115140000770_m77.sql")
        self.assertTrue(all(len(v.split("_")[0]) == 17 for v in got.values()))

    def test_main_ahead_of_the_clock_still_sorts_after(self):
        got = plan_renames(["20261113000000100_a.sql"], ["20261116000000000_future.sql"], NOW, jitter=lambda: 61)
        self.assertEqual(got, {"20261113000000100_a.sql": "20261116000101100_a.sql"})

    def test_main_ahead_of_the_clock_spreads_branches(self):
        # Two branches landed while main is ahead of the clock must not get
        # the same version (the +1 s rule gave both 20261116000001100).
        seen = {plan_renames(["20261113000000100_a.sql"], ["20261116000000000_future.sql"], NOW)["20261113000000100_a.sql"]
                for _ in range(20)}
        self.assertGreater(len(seen), 1)
        for name in seen:
            self.assertGreater(name[:17], "20261116000000000")
            self.assertLessEqual(name[:14], "20261116010000")

    def test_non_migration_names_are_ignored(self):
        self.assertEqual(plan_renames(["README.md"], ["20261114000000000_x.sql"], NOW), {})


class ApplyRenamesTest(unittest.TestCase):
    def test_rewrites_references_in_files_the_branch_changed(self):
        with tempfile.TemporaryDirectory() as d:
            def git(*a):
                subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", *a], cwd=d, check=True, capture_output=True)
            git("init", "-q", "-b", "main")
            Path(d, "migrations").mkdir()
            Path(d, "docs").mkdir()
            Path(d, "docs/other.md").write_text("main doc 20261113000000100\n")
            git("add", "-A"); git("commit", "-qm", "base")
            git("checkout", "-qb", "feature")
            Path(d, "migrations/20261113000000100_a.sql").write_text("-- filename: 20261113000000100_a.sql\n")
            Path(d, "docs/adr.md").write_text("Migration 20261113000000100.\n")
            git("add", "-A"); git("commit", "-qm", "feature")
            cwd = os.getcwd()
            os.chdir(d)
            try:
                touched = apply_renames({"20261113000000100_a.sql": "20261115140000100_a.sql"}, "main")
            finally:
                os.chdir(cwd)
            self.assertEqual(touched, ["docs/adr.md"])
            self.assertEqual(Path(d, "docs/adr.md").read_text(), "Migration 20261115140000100.\n")
            self.assertEqual(Path(d, "migrations/20261115140000100_a.sql").read_text(), "-- filename: 20261115140000100_a.sql\n")
            # A file the branch did not change is left alone.
            self.assertEqual(Path(d, "docs/other.md").read_text(), "main doc 20261113000000100\n")


if __name__ == "__main__":
    unittest.main()
