#!/usr/bin/env python3
"""Verify a public SDK tree and pick the version a release publishes it as.

Run sdk_mirror.py build first, then:
  python3 scripts/sdk_release.py --repo gregale-js --tag v0.1.18-rc.418 \
    --tree /tmp/js --out /tmp/js-release

A registry version can never change its bytes, and generated SDK code changes
in most releases. So the release picks the version instead of asking for a
bump commit first:

  - a version in the source that is newer than every published one is used as
    it is, which is how a minor or major version ships;
  - otherwise the tree is built as the newest published version. The same bytes
    mean nothing changed, and nothing is published;
  - different bytes are published as the next patch version.

Every candidate goes through sdk_install_check.py. The result is
<out>/sdk-release.json, and the same fields are appended to $GITHUB_OUTPUT.
Nothing is published here. Standard library only.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parents[1]
STABLE = re.compile(r"(\d+)\.(\d+)\.(\d+)")
RELEASE_TAG = re.compile(r"v(\d+)\.(\d+)\.(\d+)(?:-rc\.(\d+))?")
PACKAGES = {"gregale-js": "@gregale/sdk-node", "gregale-python": "gregale-sdk"}

# Each file that carries the version, and the one line that does.
VERSION_LINES = {
    "gregale-js": {"packages/sdk-node/package.json": r'(?m)^(  "version": ")([^"]+)(",)$'},
    "gregale-python": {
        "pyproject.toml": r'(?m)^(version = ")([^"]+)(")$',
        "gregale/__init__.py": r'(?m)^(__version__ = ")([^"]+)(")$',
    },
}


class ReleaseError(Exception):
    pass


def parse(version: str) -> tuple[int, int, int] | None:
    """A stable X.Y.Z version, or None for a prerelease or anything else."""
    match = STABLE.fullmatch(version)
    return tuple(map(int, match.groups())) if match else None


def newest(published: dict) -> str | None:
    stable = [v for v in published if parse(v)]
    return max(stable, key=parse) if stable else None


def first_candidate(declared: str, published: dict) -> str:
    """The version to build first: the source's if it is new, else the newest."""
    if not parse(declared):
        raise ReleaseError(f"source version {declared!r} is not X.Y.Z")
    latest = newest(published)
    if latest is None or parse(declared) > parse(latest):
        return declared
    return latest


def next_patch(version: str) -> str:
    major, minor, patch = parse(version)
    return f"{major}.{minor}.{patch + 1}"


def tag_key(tag: str) -> tuple | None:
    match = RELEASE_TAG.fullmatch(tag)
    if not match:
        return None
    major, minor, patch, rc = match.groups()
    return int(major), int(minor), int(patch), float("inf") if rc is None else int(rc)


def not_publishing(tag: str, tags: list[str]) -> str | None:
    """Why this tag must not publish, or None. A rerun of an old release must
    not publish its older SDK as the newest version, and a special tag such as
    v0.1.18-ovh.1 has no place in that order."""
    mine = tag_key(tag)
    if mine is None:
        return f"{tag} is not a vX.Y.Z or vX.Y.Z-rc.N release"
    newer = [t for t in tags if (tag_key(t) or (0,)) > mine]
    return f"{max(newer, key=tag_key)} is newer than {tag}" if newer else None


def remote_tags() -> list[str]:
    out = subprocess.run(
        ["git", "ls-remote", "--tags", "--refs", "origin", "v*"],
        cwd=ROOT, check=True, capture_output=True, text=True, timeout=60,
    ).stdout
    return [line.rpartition("refs/tags/")[2] for line in out.splitlines()]


def fetch_json(url: str, attempts: int = 4) -> dict | None:
    """The registry document, or None when the package does not exist."""
    for attempt in range(1, attempts + 1):
        try:
            with urlopen(Request(url, headers={"Accept": "application/json"}), timeout=30) as response:
                return json.load(response)
        except HTTPError as error:
            if error.code == 404:
                return None
            failure = f"HTTP {error.code}"
        except (URLError, TimeoutError, ValueError) as error:
            failure = str(error)
        if attempt < attempts:
            time.sleep(attempt * 5)
    raise ReleaseError(f"{url}: {failure}")


def published_digests(repo: str) -> dict[str, set[str]]:
    """Every version the registry has, with the digests of its files."""
    if repo == "gregale-js":
        # npm's CDN keeps this document for 5 minutes, which would hide a version
        # published just before. A unique query is never in that cache. PyPI
        # clears its own cache on every upload.
        doc = fetch_json(f"https://registry.npmjs.org/@gregale%2Fsdk-node?fresh={time.time_ns()}") or {}
        return {v: {m["dist"]["integrity"]} for v, m in doc.get("versions", {}).items()}
    doc = fetch_json("https://pypi.org/pypi/gregale-sdk/json") or {}
    return {v: {f["digests"]["sha256"] for f in files} for v, files in doc.get("releases", {}).items()}


def digest(repo: str, artifact: Path) -> str:
    """The artifact's digest in the form its registry reports."""
    data = artifact.read_bytes()
    if repo == "gregale-js":
        return "sha512-" + base64.b64encode(hashlib.sha512(data).digest()).decode()
    return hashlib.sha256(data).hexdigest()


def declared_version(repo: str, tree: Path) -> str:
    found = set()
    for name, pattern in VERSION_LINES[repo].items():
        matches = re.findall(pattern, (tree / name).read_text())
        if len(matches) != 1:
            raise ReleaseError(f"{name}: expected one version line, found {len(matches)}")
        found.add(matches[0][1])
    if len(found) != 1:
        raise ReleaseError(f"the source declares different versions: {sorted(found)}")
    return found.pop()


def stamp(repo: str, tree: Path, version: str) -> None:
    for name, pattern in VERSION_LINES[repo].items():
        path = tree / name
        path.write_text(re.sub(pattern, rf"\g<1>{version}\g<3>", path.read_text()))
    if repo == "gregale-js":
        # npm ci refuses a lockfile that disagrees with package.json.
        path = tree / "packages/sdk-node/package-lock.json"
        lock = json.loads(path.read_text())
        lock["version"] = lock["packages"][""]["version"] = version
        path.write_text(json.dumps(lock, indent=2, ensure_ascii=False) + "\n")


def build(repo: str, tree: Path, version: str, out: Path) -> Path:
    """Stamp a copy of tree, build and exercise it; return the artifact."""
    work = out / f"tree-{version}"
    shutil.copytree(tree, work)
    stamp(repo, work, version)
    package = out / f"package-{version}"
    subprocess.run(
        [sys.executable, str(ROOT / "scripts/sdk_install_check.py"),
         "--repo", repo, "--tree", str(work), "--out", str(package)],
        check=True,
    )
    report = json.loads((package / "sdk-install.json").read_text())
    if report["package"] != {"name": PACKAGES[repo], "version": version}:
        raise ReleaseError(f"built {report['package']}, expected {PACKAGES[repo]} {version}")
    return package / report["artifacts"][0]["filename"]


def release(repo: str, tree: Path, out: Path, published: dict[str, set[str]], build=build) -> dict:
    version = first_candidate(declared_version(repo, tree), published)
    artifact = build(repo, tree, version, out)
    if version in published:
        if digest(repo, artifact) in published[version]:
            return {"publish": False, "version": version, "artifact": str(artifact)}
        version = next_patch(version)
        artifact = build(repo, tree, version, out)
    return {"publish": True, "version": version, "artifact": str(artifact)}


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--repo", required=True, choices=sorted(PACKAGES))
    parser.add_argument("--tag", help="the release tag being published; omit it for a dry run")
    parser.add_argument("--tree", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args(argv)
    tree, out = args.tree.resolve(), args.out.resolve()
    if out.exists() and any(out.iterdir()):
        parser.error("--out must be a new or empty directory")
    out.mkdir(parents=True, exist_ok=True)
    name = PACKAGES[args.repo]
    try:
        reason = not_publishing(args.tag, remote_tags()) if args.tag else None
        if reason:
            result = {"publish": False, "version": "", "artifact": ""}
            print(f"::notice::{reason}; {name} is not published.")
        else:
            result = release(args.repo, tree, out, published_digests(args.repo))
            state = "will be published" if result["publish"] else "is already published with these bytes"
            print(f"::notice::{name} {result['version']} {state}.")
    except (ReleaseError, subprocess.SubprocessError, OSError, KeyError, ValueError) as error:
        print(f"::error::sdk_release: {error}", file=sys.stderr)
        return 1
    (out / "sdk-release.json").write_text(json.dumps(result, indent=2) + "\n")
    if os.environ.get("GITHUB_OUTPUT"):
        with open(os.environ["GITHUB_OUTPUT"], "a") as output:
            output.write(f"publish={str(result['publish']).lower()}\n")
            output.write(f"version={result['version']}\nartifact={result['artifact']}\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
