#!/usr/bin/env python3
"""Unit test for trim_go_cache.sh."""
import os
import pathlib
import subprocess
import tempfile
import time
import unittest

SCRIPT = pathlib.Path(__file__).with_name("trim_go_cache.sh")
BIG = "x" * 100_000


class TrimTest(unittest.TestCase):
    def trim(self, root, started):
        subprocess.run([SCRIPT], check=True, capture_output=True, env={
            "PATH": os.environ["PATH"], "HOME": str(root), "GO_BUILD_CACHE": str(root / "build"),
            "GOLANGCI_LINT_CACHE": str(root / "lint"), "JOB_STARTED_AT": str(int(started))})

    def test_keeps_entries_the_job_wrote_or_may_have_read(self):
        with tempfile.TemporaryDirectory() as tmp:
            root, now = pathlib.Path(tmp), time.time()
            (root / "build/00").mkdir(parents=True)
            # Go does not refresh an entry used within the last hour, so one
            # from 30 minutes before the job started may have been read.
            ages = {"00/new-a": 1, "00/recent-a": 70, "00/old-a": 200, "00/old-small-a": 200, "README": 9000, "trim.txt": 9000}
            for name, minutes in ages.items():
                f = root / "build" / name
                f.write_text("x" if "small" in name else BIG)
                os.utime(f, (now - minutes * 60,) * 2)
            self.trim(root, now - 40 * 60)
            left = {str(p.relative_to(root / "build")) for p in (root / "build").rglob("*") if p.is_file()}
            self.assertEqual(left, {"00/new-a", "00/recent-a", "00/old-small-a", "README", "trim.txt"})

    def test_keeps_lint_facts_for_days(self):
        # A cached package's dependency facts are not read, so not refreshed.
        with tempfile.TemporaryDirectory() as tmp:
            root, now = pathlib.Path(tmp), time.time()
            (root / "lint/00").mkdir(parents=True)
            for name, days in {"yesterday-a": 1, "last-week-a": 7}.items():
                f = root / "lint/00" / name
                f.write_text(BIG)
                os.utime(f, (now - days * 86400,) * 2)
            self.trim(root, now)
            self.assertEqual([p.name for p in (root / "lint/00").iterdir()], ["yesterday-a"])


if __name__ == "__main__":
    unittest.main()
