#!/usr/bin/env python3
"""Unit tests for tested_tree.py (docs/adr/20261122170000-continuous-unit-lane.md)."""
import importlib.util
import pathlib
import re
import unittest

HERE = pathlib.Path(__file__).parent
spec = importlib.util.spec_from_file_location("tested_tree", HERE / "tested_tree.py")
tt = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tt)

T, H = "t" * 40, "h" * 40
PULL = {"number": 7, "merge_commit_sha": T, "merged_at": "2026-11-22T10:00:00Z"}


def decide(pull=PULL, light=True, head=H, trees=None, ancestor=True, diffs=None):
    trees = trees or {T: "tree1", H: "tree1"}
    diffs = diffs or {(f"{T}^", T): ["pkg/apid/a.go"], (H, T): ["pkg/meter/m.go"]}
    return tt.decide(T, pull, light_ok=lambda h: light, fetch_head=lambda p: head,
                     tree=lambda s: trees[s], ancestor=lambda a, b: ancestor,
                     diff=lambda a, b: diffs.get((a, b), []))


class DecideTest(unittest.TestCase):
    def test_up_to_date_head_with_the_shipped_tree_and_green_light_is_tested(self):
        got = decide()
        self.assertEqual(got["verdict"], "tested")
        self.assertEqual(got["paths"], [])
        self.assertEqual((got["pull"], got["head"]), (7, H))

    def test_main_moved_tests_what_ci_did_not_see_together(self):
        got = decide(ancestor=False, trees={T: "tree2", H: "tree1"})
        self.assertEqual(got["verdict"], "run")
        self.assertIn("did not hold main's previous commit", got["reason"])
        self.assertEqual(got["paths"], ["pkg/apid/a.go", "pkg/meter/m.go"])

    def test_green_head_under_a_moved_main_tests_only_the_interaction(self):
        got = decide(ancestor=False, trees={T: "tree2", H: "tree1"})
        self.assertEqual(got["interaction"], {"own": ["pkg/apid/a.go"], "others": ["pkg/meter/m.go"]})
        self.assertIn("both its change and the merges since affect", got["reason"])

    def test_head_ci_did_not_pass_on_tests_every_affected_package(self):
        got = decide(ancestor=False, trees={T: "tree2", H: "tree1"}, light=False)
        self.assertNotIn("interaction", got)
        self.assertEqual(got["paths"], ["pkg/apid/a.go", "pkg/meter/m.go"])

    def test_select_takes_packages_both_sides_affect(self):
        graph = {"pkg/apid/a.go": ["./pkg/apid", "./cmd/apid"], "pkg/meter/m.go": ["./pkg/meter", "./cmd/apid"],
                 "pkg/wire/w.go": ["./pkg/wire", "./pkg/apid", "./pkg/meter", "./cmd/apid"]}

        def affected(paths, kind):
            return sorted({p for path in paths for p in graph[path]})
        cases = [
            ("disjoint changes meet in a shared dependent",
             {"interaction": {"own": ["pkg/apid/a.go"], "others": ["pkg/meter/m.go"]}}, ["./cmd/apid"]),
            ("a file both sides changed keeps all its packages",
             {"interaction": {"own": ["pkg/wire/w.go"], "others": ["pkg/wire/w.go"]}}, graph["pkg/wire/w.go"]),
            ("no other merge: nothing CI did not see",
             {"interaction": {"own": ["pkg/apid/a.go"], "others": []}}, []),
            ("without interaction every affected package",
             {"paths": ["pkg/apid/a.go", "pkg/meter/m.go"]}, ["./cmd/apid", "./pkg/apid", "./pkg/meter"]),
        ]
        for name, plan, want in cases:
            with self.subTest(name):
                self.assertEqual(tt.select(plan, "test", affected=affected), sorted(want))

    def test_same_ancestry_but_other_tree_runs(self):
        got = decide(trees={T: "tree2", H: "tree1"})
        self.assertEqual(got["verdict"], "run")
        self.assertIn("tree differs", got["reason"])

    def test_light_not_passed_runs(self):
        got = decide(light=False)
        self.assertEqual(got["verdict"], "run")
        self.assertIn("ci-light did not pass", got["reason"])

    def test_no_pull_or_unfetchable_head_tests_the_commit_alone(self):
        for kw, why in (({"pull": None}, "no merged pull request"), ({"head": None}, "cannot fetch")):
            with self.subTest(why=why):
                got = decide(**kw)
                self.assertEqual(got["verdict"], "run")
                self.assertIn(why, got["reason"])
                self.assertEqual(got["paths"], ["pkg/apid/a.go"])


class SinceTest(unittest.TestCase):
    def test_commits_since(self):
        self.assertEqual(tt.commits_since("", T), [T])
        self.assertEqual(tt.commits_since("s", T, revs=[T, "b", "a"]), [T, "b", "a"])

    def test_an_earlier_merge_that_needs_a_run_makes_the_release_run(self):
        # A and B break pkg/sched together; B never shipped; T is up to date.
        tested = decide()
        b = {"verdict": "run", "reason": "#6: B", "pull": 6, "head": "b", "paths": ["pkg/sched/b.go"],
             "interaction": {"own": ["pkg/sched/b.go"], "others": ["pkg/sched/a.go"]}}
        got = tt.combine([tested, b])
        self.assertEqual((got["verdict"], got["reason"], got["paths"]), ("run", "#6: B", ["pkg/sched/b.go"]))
        self.assertEqual(got["pull"], 7)

    def test_every_commit_tested_is_tested(self):
        self.assertEqual(tt.combine([decide(), decide()])["verdict"], "tested")

    def test_the_released_commit_alone_keeps_its_plan(self):
        plan = decide(light=False)
        self.assertEqual(tt.combine([plan]), plan)


class MergedPullTest(unittest.TestCase):
    def test_only_the_pull_this_commit_merged(self):
        class GH:
            def get(self, path, params=None):
                assert path == f"commits/{T}/pulls"
                return [{"number": 5, "merge_commit_sha": "x" * 40, "merged_at": "t"},
                        {"number": 6, "merge_commit_sha": T, "merged_at": None}, PULL]
        self.assertEqual(tt.merged_pull(GH(), T)["number"], 7)

    def test_normalise(self):
        self.assertEqual(tt.normalise("./pkg/apid"), "github.com/onebox-faas/faas/pkg/apid")
        self.assertEqual(tt.normalise("github.com/onebox-faas/faas/cmd/x"), "github.com/onebox-faas/faas/cmd/x")


class BuildMemoryTest(unittest.TestCase):
    """The build job stays inside the build runner's memory limit: at that
    limit the kernel throttles the job instead of failing it, and from
    2026-12-22 nearly every unit build hung there until its timeout."""

    def setUp(self):
        root = HERE.parent.parent
        workflow = (root / ".github/workflows/release-units.yml").read_text(encoding="utf-8")
        self.build = workflow[workflow.index("\n  build:\n"):workflow.index("\n  warm-build-cache:\n")]
        makefile = (root / "Makefile").read_text(encoding="utf-8")
        self.heavy = re.search(r"^TEST_HEAVY_PKGS \?= (.+)$", makefile, re.M).group(1).split()

    def test_every_step_compiles_under_the_soft_limit(self):
        job_env = self.build[self.build.index("\n    env:\n"):self.build.index("\n    steps:\n")]
        self.assertRegex(job_env, r"\n      GOMEMLIMIT: 3GiB\n")
        self.assertRegex(job_env, r"\n      GOFLAGS: -p=2\n")

    def test_tests_compile_one_package_at_a_time_and_end(self):
        runs = re.findall(r"^.*\bgo test\b.*$", self.build, re.M)
        commands = [r.strip() for r in runs if not r.strip().startswith(("#", "echo"))]
        self.assertEqual(commands, ['timeout -k 30s "$left" go test -p 1 -ldflags=-w -count=1 "$@" || rc=$?'])
        # Inside the job's timeout, and never 0, which `timeout` reads as "no limit".
        self.assertIn("left=$(( 1500 - SECONDS ))", self.build)
        self.assertIn("(( left > 0 )) || left=1", self.build)
        self.assertGreater(int(re.search(r"^    timeout-minutes: (\d+)$", self.build, re.M).group(1)) * 60, 1500)

    def test_heavy_test_packages_compile_bounded(self):
        flags = re.search(r"^ +GOFLAGS: '(.+)'$", self.build, re.M).group(1)
        for package in [*self.heavy, "pkg/api", "pkg/api_test"]:
            with self.subTest(package=package):
                self.assertIn(f'"-gcflags=github.com/onebox-faas/faas/{package}=-dwarf=false -c=1"', flags)


if __name__ == "__main__":
    unittest.main()
