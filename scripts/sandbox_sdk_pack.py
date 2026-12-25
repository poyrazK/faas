#!/usr/bin/env python3
"""Version, pack and install-check the sandbox SDKs (ADR-20261027090013 §12).

Beta accounts get the sandbox SDKs as package files, and release.yml publishes
the same files to npm and PyPI while PUBLISH_SANDBOX_SDKS is true
(sdk/README-publishing.md). This script:

  check    every package is at sdk/SANDBOX_SDK_VERSION; the adapters depend
           on that version of the E2B client they wrap
  pack     builds npm tarballs and Python wheels into --out. In the repo the
           TypeScript adapters link the E2B client as file:../sandbox-e2b,
           for development and tests; a packed adapter depends on its
           version instead, so it installs from the files alone
  verify   installs the files from --out into a new npm project and a new
           virtualenv, outside the repo, and imports every package. With
           --live (and GREGALE_API_KEY) it then runs each adapter's live
           smoke against the installed packages, opening and closing real
           sessions
  unpublished
           prints the files in --out of one kind (npm or python) whose
           version the public registry does not have, in publishing order

    python3 scripts/sandbox_sdk_pack.py check
    python3 scripts/sandbox_sdk_pack.py pack --out dist/sandbox-sdk
    python3 scripts/sandbox_sdk_pack.py verify --out dist/sandbox-sdk [--live]

Standard library only, so check runs anywhere.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import tomllib
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SDK = ROOT / "sdk"
VERSION_FILE = SDK / "SANDBOX_SDK_VERSION"

# The E2B clients first: the adapters build and install on top of them.
NPM = ["sandbox-e2b", "agents-sandbox", "deepagents-sandbox", "mastra-sandbox", "acp-sandbox"]
PYTHON = ["sandbox-e2b-python", "openai-agents-gregale", "langchain-gregale", "acp-gregale", "harbor-gregale", "verifiers-gregale"]
NPM_SHIM, PY_SHIM = "@gregale/sandbox-e2b", "gregale-sandbox-e2b"
SHIM_LINK = "file:../sandbox-e2b"
# Directories never packed.
SKIP = {"node_modules", "dist-test", ".venv", "__pycache__", "build", ".pytest_cache"}


def npm_version() -> str:
    v = VERSION_FILE.read_text().strip()
    if not re.fullmatch(r"\d+\.\d+\.\d+(-(alpha|beta|rc)\.\d+)?", v):
        raise SystemExit(f"{VERSION_FILE}: {v!r} is not X.Y.Z or X.Y.Z-(alpha|beta|rc).N")
    return v


def pep440(v: str) -> str:
    """0.1.0-beta.1 as Python writes it: 0.1.0b1."""
    m = re.fullmatch(r"(\d+\.\d+\.\d+)(?:-(alpha|beta|rc)\.(\d+))?", v)
    assert m, v
    base, tag, n = m.groups()
    if not tag:
        return base
    return base + {"alpha": "a", "beta": "b", "rc": "rc"}[tag] + n


def problems() -> list[str]:
    v = npm_version()
    pv = pep440(v)
    out: list[str] = []
    for name in NPM:
        pkg = json.loads((SDK / name / "package.json").read_text())
        if pkg.get("version") != v:
            out.append(f"sdk/{name}/package.json: version {pkg.get('version')}, want {v}")
        lock = json.loads((SDK / name / "package-lock.json").read_text())
        if lock.get("version") != v or lock["packages"][""].get("version") != v:
            out.append(f"sdk/{name}/package-lock.json: version {lock.get('version')}, want {v}")
        linked = lock["packages"].get("../sandbox-e2b")
        if linked is not None and linked.get("version") != v:
            out.append(f"sdk/{name}/package-lock.json: ../sandbox-e2b at {linked.get('version')}, want {v}")
        dep = (pkg.get("dependencies") or {}).get(NPM_SHIM)
        if dep is not None and dep != SHIM_LINK:
            out.append(f"sdk/{name}/package.json: {NPM_SHIM} is {dep!r}; the repo links it as {SHIM_LINK!r} and pack sets the version")
    for name in PYTHON:
        project = tomllib.loads((SDK / name / "pyproject.toml").read_text())["project"]
        if project.get("version") != pv:
            out.append(f"sdk/{name}/pyproject.toml: version {project.get('version')}, want {pv}")
        for dep in project.get("dependencies", []):
            if re.split(r"[<>=!~ \[]", dep, maxsplit=1)[0] == PY_SHIM and dep != f"{PY_SHIM}=={pv}":
                out.append(f"sdk/{name}/pyproject.toml: depends on {dep!r}, want {PY_SHIM}=={pv}")
    return out


def run(cmd: list[str], cwd: Path, env: dict[str, str] | None = None) -> None:
    print(f"$ {' '.join(cmd)}  (in {cwd})", flush=True)
    subprocess.run(cmd, cwd=cwd, check=True, env=env)


def staged_copy(src: Path, dest: Path) -> Path:
    shutil.copytree(src, dest, ignore=lambda _d, names: [n for n in names if n in SKIP or n.endswith(".egg-info")])
    return dest


def pack(out: Path) -> None:
    if problems():
        raise SystemExit("versions disagree: run `check` first")
    v = npm_version()
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="sandbox-sdk-pack-") as tmp:
        stage = Path(tmp)
        for name in NPM:
            run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], SDK / name)
            run(["npm", "run", "build"], SDK / name)
            copy = staged_copy(SDK / name, stage / name)
            pkg = json.loads((copy / "package.json").read_text())
            if (pkg.get("dependencies") or {}).get(NPM_SHIM) == SHIM_LINK:
                pkg["dependencies"][NPM_SHIM] = v
            # private stops `npm publish` in the repo, where an adapter
            # still links the E2B client by path.
            pkg.pop("private", None)
            (copy / "package.json").write_text(json.dumps(pkg, indent=2) + "\n")
            run(["npm", "pack", "--pack-destination", str(out.resolve())], copy)
        for name in PYTHON:
            copy = staged_copy(SDK / name, stage / name)
            run([sys.executable, "-m", "pip", "wheel", "--no-deps", "--disable-pip-version-check", "-q", "-w", str(out.resolve()), "."], copy)
    for f in sorted(out.iterdir()):
        print(f"  {f.name}")


def verify(out: Path, live: bool) -> None:
    files = sorted(out.iterdir())
    tgz = [str(f.resolve()) for f in files if f.suffix == ".tgz"]
    whl = [str(f.resolve()) for f in files if f.suffix == ".whl"]
    if len(tgz) != len(NPM) or len(whl) != len(PYTHON):
        raise SystemExit(f"{out}: {len(tgz)} tarballs and {len(whl)} wheels, want {len(NPM)} and {len(PYTHON)}")
    if live and not os.environ.get("GREGALE_API_KEY"):
        raise SystemExit("verify --live: set GREGALE_API_KEY")
    with tempfile.TemporaryDirectory(prefix="sandbox-sdk-verify-") as tmp:
        node = Path(tmp) / "node"
        node.mkdir()
        (node / "package.json").write_text(json.dumps({"name": "sandbox-sdk-verify", "private": True, "type": "module"}) + "\n")
        # npm installs the peers (the frameworks) too.
        run(["npm", "install", "--no-audit", "--no-fund", *tgz], node)
        names = [json.loads((SDK / n / "package.json").read_text())["name"] for n in NPM]
        imports = "; ".join(f"await import({n!r})" for n in names)
        run(["node", "--input-type=module", "-e", f"{imports}; console.log('npm packages import')"], node)

        venv = Path(tmp) / "venv"
        run([sys.executable, "-m", "venv", str(venv)], Path(tmp))
        py = str(venv / "bin" / "python")
        # verifiers pins older openai and mcp releases than the other
        # frameworks, so it gets an environment of its own, with the shim.
        rl = [f for f in whl if Path(f).name.startswith("verifiers_gregale-")]
        shim = [f for f in whl if Path(f).name.startswith("gregale_sandbox_e2b-")]
        run([py, "-m", "pip", "install", "-q", "--disable-pip-version-check", *(f for f in whl if f not in rl)], Path(tmp))
        rl_venv = Path(tmp) / "venv-verifiers"
        run([sys.executable, "-m", "venv", str(rl_venv)], Path(tmp))
        rl_py = str(rl_venv / "bin" / "python")
        run([rl_py, "-m", "pip", "install", "-q", "--disable-pip-version-check", *shim, *rl], Path(tmp))
        run([rl_py, "-I", "-c", "import verifiers_gregale; print('verifiers wheel imports')"], Path(tmp))
        run([py, "-I", "-c", "import gregale_sandbox_e2b, gregale_sandbox_e2b.aio, openai_agents_gregale, langchain_gregale, gregale_acp, harbor_gregale; print('wheels import')"], Path(tmp))

        if live:
            # -I: the smoke imports the installed wheels, never the repo's src.
            for name in ("openai-agents-gregale", "langchain-gregale", "acp-gregale", "harbor-gregale"):
                run([py, "-I", str(SDK / name / "smoke" / "live.py")], Path(tmp))
            run([rl_py, "-I", str(SDK / "verifiers-gregale" / "smoke" / "live.py")], Path(tmp))
            # The smokes compile in the repo, against the repo's E2B client.
            run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], SDK / "sandbox-e2b")
            run(["npm", "run", "build"], SDK / "sandbox-e2b")
            for name in ("deepagents-sandbox", "mastra-sandbox", "acp-sandbox"):
                live_smoke(SDK / name, node, json.loads((SDK / name / "package.json").read_text())["name"])


def on_registry(url: str) -> bool:
    """Whether the registry has this version. Any answer but 200 and 404 is
    an error, so an outage never looks like an unpublished version."""
    try:
        with urllib.request.urlopen(url, timeout=30):
            return True
    except urllib.error.HTTPError as err:
        if err.code == 404:
            return False
        raise


def unpublished(out: Path, kind: str) -> list[Path]:
    v, files = npm_version(), []
    for name in NPM if kind == "npm" else PYTHON:
        if kind == "npm":
            pkg = json.loads((SDK / name / "package.json").read_text())["name"]
            file = f"{pkg.lstrip('@').replace('/', '-')}-{v}.tgz"
            url = f"https://registry.npmjs.org/{pkg.replace('/', '%2f')}/{v}"
        else:
            pkg = tomllib.loads((SDK / name / "pyproject.toml").read_text())["project"]["name"]
            file = f"{pkg.replace('-', '_')}-{pep440(v)}-py3-none-any.whl"
            url = f"https://pypi.org/pypi/{pkg}/{pep440(v)}/json"
        if not (out / file).is_file():
            raise SystemExit(f"{out / file} is missing: run `pack` first")
        if on_registry(url):
            print(f"{pkg} {v} is already published; set a new sdk/SANDBOX_SDK_VERSION to ship changes", file=sys.stderr)
        else:
            files.append(out / file)
    return files


def live_smoke(pkg_dir: Path, node: Path, name: str) -> None:
    """Runs pkg_dir's live smoke against the installed package: the compiled
    smoke imports ../src/index.js, which is pointed at the package instead."""
    run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], pkg_dir)
    run(["npm", "run", "-s", "test:build"], pkg_dir)
    compiled = (pkg_dir / "dist-test" / "test" / "live-smoke.js").read_text()
    smoke = node / f"{pkg_dir.name}-live-smoke.mjs"
    smoke.write_text(re.sub(r"(['\"])\.\./src/index\.js\1", f"'{name}'", compiled))
    run(["node", str(smoke)], node)


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("check")
    p = sub.add_parser("pack")
    p.add_argument("--out", type=Path, required=True)
    p = sub.add_parser("verify")
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--live", action="store_true")
    p = sub.add_parser("unpublished")
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--kind", choices=("npm", "python"), required=True)
    args = ap.parse_args()
    if args.cmd == "check":
        found = problems()
        for line in found:
            print(line, file=sys.stderr)
        if found:
            raise SystemExit(1)
        print(f"sandbox SDKs at {npm_version()} ({pep440(npm_version())})")
    elif args.cmd == "pack":
        pack(args.out)
    elif args.cmd == "unpublished":
        for file in unpublished(args.out, args.kind):
            print(file)
    else:
        verify(args.out, args.live)


if __name__ == "__main__":
    main()
