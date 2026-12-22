#!/usr/bin/env python3
"""A release publishes changed SDK bytes under a new version, and only then."""
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("sdk_release", Path(__file__).with_name("sdk_release.py"))
sdk = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sdk)

ROOT = Path(__file__).resolve().parents[1]


def python_tree(root: Path, version="0.1.12", code="v = 1\n") -> Path:
    (root / "gregale").mkdir(parents=True)
    (root / "pyproject.toml").write_text(f'[tool.poetry]\nname = "gregale-sdk"\nversion = "{version}"\n')
    (root / "gregale/__init__.py").write_text(f'__version__ = "{version}"\n{code}')
    return root


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        self.built = []

    def build(self, repo, tree, version, out):
        """Stands in for the wheel build: the artifact is the stamped source."""
        self.built.append(version)
        work = self.dir / f"built-{len(self.built)}"
        sdk.shutil.copytree(tree, work)
        sdk.stamp(repo, work, version)
        artifact = work / "artifact"
        artifact.write_text((work / "gregale/__init__.py").read_text())
        return artifact

    def published(self, code="v = 1\n", *versions):
        out = {}
        for version in versions:
            artifact = self.dir / "published"
            artifact.write_text(f'__version__ = "{version}"\n{code}')
            out[version] = {sdk.digest("gregale-python", artifact)}
        return out

    def release(self, tree, published):
        return sdk.release("gregale-python", tree, self.dir / "out", published, build=self.build)

    def test_unchanged_code_publishes_nothing(self):
        tree = python_tree(self.dir / "src")
        got = self.release(tree, self.published("v = 1\n", "0.1.11", "0.1.12"))
        self.assertEqual((got["publish"], got["version"], self.built), (False, "0.1.12", ["0.1.12"]))

    def test_changed_code_takes_the_next_patch(self):
        tree = python_tree(self.dir / "src", code="v = 2\n")
        got = self.release(tree, self.published("v = 1\n", "0.1.11", "0.1.12"))
        self.assertEqual((got["publish"], got["version"], self.built), (True, "0.1.13", ["0.1.12", "0.1.13"]))
        self.assertIn('"0.1.13"', Path(got["artifact"]).read_text())
        self.assertEqual(sdk.declared_version("gregale-python", tree), "0.1.12", "the source tree must stay as it was")

    def test_source_version_behind_the_registry(self):
        # The registry moves on without a commit here, so the source lags.
        tree = python_tree(self.dir / "src", version="0.1.9", code="v = 2\n")
        got = self.release(tree, self.published("v = 1\n", "0.1.9", "0.1.10", "0.1.12"))
        self.assertEqual((got["publish"], got["version"]), (True, "0.1.13"))

    def test_newer_source_version_is_used_as_it_is(self):
        tree = python_tree(self.dir / "src", version="0.2.0")
        got = self.release(tree, self.published("v = 1\n", "0.1.12"))
        self.assertEqual((got["publish"], got["version"], self.built), (True, "0.2.0", ["0.2.0"]))

    def test_first_publication(self):
        got = self.release(python_tree(self.dir / "src", version="0.1.0"), {})
        self.assertEqual((got["publish"], got["version"]), (True, "0.1.0"))

    def test_versions_compare_as_numbers_and_skip_prereleases(self):
        self.assertEqual(sdk.newest({"0.1.9": set(), "0.1.12": set(), "0.0.0-stage": set(), "9.0.0rc1": set()}), "0.1.12")

    def test_disagreeing_source_versions_fail(self):
        tree = python_tree(self.dir / "src")
        (tree / "gregale/__init__.py").write_text('__version__ = "0.1.11"\n')
        with self.assertRaises(sdk.ReleaseError):
            sdk.declared_version("gregale-python", tree)


class TagTest(unittest.TestCase):
    def test_a_rerun_of_an_older_release_publishes_nothing(self):
        tags = ["v0.1.18-rc.99", "v0.1.18-rc.417", "v0.1.18-rc.418", "v0", "cli-channel", "v0.1.18-ovh.1"]
        self.assertEqual(sdk.not_publishing("v0.1.18-rc.417", tags), "v0.1.18-rc.418 is newer than v0.1.18-rc.417")
        self.assertIsNone(sdk.not_publishing("v0.1.18-rc.418", tags))

    def test_a_final_release_is_newer_than_its_candidates(self):
        self.assertEqual(sdk.not_publishing("v0.1.18-rc.418", ["v0.1.18"]), "v0.1.18 is newer than v0.1.18-rc.418")
        self.assertIsNone(sdk.not_publishing("v0.1.18", ["v0.1.18-rc.418", "v0.1.18"]))

    def test_a_special_tag_publishes_nothing(self):
        # release.yml runs on every v*.*.* tag.
        self.assertIn("v0.1.18-ovh.1 is not", sdk.not_publishing("v0.1.18-ovh.1", ["v0.1.18-rc.1"]))


class RegistryTest(unittest.TestCase):
    def test_every_npm_read_misses_the_cdn_cache(self):
        urls = []
        with mock.patch.object(sdk, "fetch_json", lambda url: urls.append(url)):
            self.assertEqual(sdk.published_digests("gregale-js"), {})
            sdk.published_digests("gregale-js")
        self.assertEqual(len(set(urls)), 2, urls)


class SourceTest(unittest.TestCase):
    """The version lines this script rewrites exist in the real packages."""

    def test_real_sources_can_be_stamped(self):
        for repo, source, target in (
            ("gregale-js", "sdk/node", "packages/sdk-node"),
            ("gregale-python", "sdk/python", "."),
        ):
            with self.subTest(repo=repo), tempfile.TemporaryDirectory() as tmp:
                tree = Path(tmp)
                names = list(sdk.VERSION_LINES[repo])
                if repo == "gregale-js":
                    names.append("packages/sdk-node/package-lock.json")
                for name in names:
                    copy = tree / name
                    copy.parent.mkdir(parents=True, exist_ok=True)
                    copy.write_text((ROOT / source / Path(name).relative_to(target)).read_text())
                before = {name: (tree / name).read_text() for name in names}
                declared = sdk.declared_version(repo, tree)
                sdk.stamp(repo, tree, "9.8.7")
                self.assertEqual(sdk.declared_version(repo, tree), "9.8.7")
                if repo == "gregale-js":
                    lock = json.loads((tree / names[-1]).read_text())
                    self.assertEqual((lock["version"], lock["packages"][""]["version"]), ("9.8.7", "9.8.7"))
                sdk.stamp(repo, tree, declared)
                self.assertEqual({name: (tree / name).read_text() for name in names}, before)


if __name__ == "__main__":
    unittest.main()
