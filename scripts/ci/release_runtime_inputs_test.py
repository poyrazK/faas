#!/usr/bin/env python3
"""release.yml pins runtime images by the newest commit that changed their
inputs. A file the Dockerfiles copy but the list omits ships a release with
old images and no error (rc.423 went out without its tracing fix)."""

import pathlib
import re
import shlex
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]


def release_inputs() -> list[str]:
    text = (ROOT / ".github/workflows/release.yml").read_text()
    block = re.search(r'RUNTIME_SOURCE_SHA="\$\(git log [^\n]*\\\n(.*?)\)"', text, re.S)
    assert block, "RUNTIME_SOURCE_SHA path list not found in release.yml"
    return [line.strip(" \\") for line in block.group(1).splitlines()]


def copied_sources(dockerfile: pathlib.Path) -> list[str]:
    text = dockerfile.read_text().replace("\\\n", " ")
    sources = []
    for line in text.splitlines():
        if not re.match(r"\s*(COPY|ADD)\s", line) or "--from=" in line:
            continue
        args = [a for a in shlex.split(line)[1:] if not a.startswith("--")]
        sources += [a for a in args[:-1] if "://" not in a]
    return sources


class ReleaseRuntimeInputs(unittest.TestCase):
    def test_every_copied_file_is_a_release_input(self):
        inputs = release_inputs()
        dockerfiles = [p for p in inputs if p.endswith(".Dockerfile")]
        self.assertGreaterEqual(len(dockerfiles), 8)
        for name in dockerfiles:
            sources = copied_sources(ROOT / name)
            for source in sources:
                covered = any(source.rstrip("/") == p or source.startswith(p + "/") for p in inputs)
                self.assertTrue(covered, f"{name} copies {source}; add it to RUNTIME_SOURCE_SHA in release.yml")

    def test_inputs_exist(self):
        for path in release_inputs():
            self.assertTrue((ROOT / path).exists(), f"{path} in release.yml does not exist")


if __name__ == "__main__":
    unittest.main()
