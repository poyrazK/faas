"""Qualify published Git preview channels and a protected FastAPI fixture.

Run channel checks and hosted checks in separate processes. Never pass OAuth
credentials to the installer, npm or a downloaded executable.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

import qualify_release as release

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "ops"))
from mcp_canary import LEGACY_PROTOCOL, MCP

ENDPOINT = "https://api.gregale.dev/mcp"
PLAN = "gregale_plan_first_git_preview"
LIST = "gregale_list_first_git_previews"
CONTINUE = "gregale_continue_first_git_preview"
HISTORY = "gregale_list_app_deployments"
SEARCH = "gregale_search_docs"
TOOLS = {PLAN, LIST, CONTINUE, SEARCH, HISTORY, "gregale_context"}
REPOSITORY = re.compile(r"https://github\.com/[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+")
DEPLOYMENT = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}")


def require(ok, code, status="failed"):
    if not ok:
        raise release.QualificationError(code, status)


def channels(tag, report):
    require(not os.getenv("PREVIEW_OAUTH_TOKEN"), "separate_oauth_from_installers")
    with tempfile.TemporaryDirectory(prefix="gregale-channel-") as work:
        root = Path(work)
        env = {"HOME": work, "PATH": os.environ["PATH"], "NO_COLOR": "1"}
        artifact = {}
        release.prepare_cli(tag, root, artifact)
        report.update(cli_sha256=artifact["cli_sha256"], source_sha=artifact["cli_source_sha"])
        system, arch = release.host_target()
        channel = "rc" if "-" in tag else "latest"
        report.update(npm_channel=channel)

        def run(*args):
            return subprocess.run(args, cwd=work, env=env, check=True, timeout=180,
                                  capture_output=True, text=True).stdout

        def check_cli(cli, binary, name):
            require(release.digest(binary) == artifact["cli_sha256"], name + "_binary_mismatch")
            identity = json.loads(run(str(cli), "version", "--json"))
            require(identity.get("version") == tag and identity.get("git_sha") == artifact["cli_source_sha"],
                    name + "_source_mismatch")
            report[name + "_binary_matches"] = True
            for args, marker in [(("start",), "--source-root"), (("resume",), "GITHUB_URL"),
                                 (("promote",), "URL"),
                                 (("preview", "first", "run"), "--resume")]:
                try:
                    help_text = run(str(cli), *args, "--help")
                except subprocess.CalledProcessError:
                    help_text = ""
                require(marker in help_text, name + "_" + "_".join(args) + "_unavailable")
            report[name] = "passed"

        def curl_install():
            installer = root / "install.sh"
            run("curl", "--proto", "=https", "--proto-redir", "=https", "-fsSL",
                "https://get.gregale.dev", "-o", str(installer))
            target = root / "installer"
            target.mkdir()
            run("sh", str(installer), "--dir", str(target), "--version", tag)
            check_cli(target / "gregale", target / "gregale", "curl")

        def npm_install():
            prefix = root / "npm"
            run("npm", "install", "--prefix", str(prefix), "--global", "--ignore-scripts",
                "--no-fund", "--no-audit", "gregale@" + channel)
            package = prefix / "lib/node_modules/gregale"
            version = json.loads((package / "package.json").read_text())["version"]
            require(version == tag[1:], "npm_channel_mismatch")
            native = run("node", "-e", "const r=require('module').createRequire(process.argv[1]);"
                         "console.log(r.resolve(process.argv[2]))", str(package / "package.json"),
                         f"@gregale/cli-{system}-{arch}/bin/gregale").strip()
            check_cli(prefix / "bin/gregale", Path(native), "npm")

        for name, install in (("curl", curl_install), ("npm", npm_install)):
            try:
                install()
            except release.QualificationError as exc:
                report[name] = exc.code
            except Exception:
                report[name] = "install_failed"
        require(report["npm"] == report["curl"] == "passed", "channel_check_failed")



def call(client, tool, **args):
    result, _ = client.call(tool, args)
    data = result.get("structuredContent")
    require(isinstance(data, dict), "missing_structured_result")
    return data


def connect(token, account):
    client = MCP(ENDPOINT, token=token, protocol=LEGACY_PROTOCOL)
    client.rpc("initialize", {"protocolVersion": LEGACY_PROTOCOL, "capabilities": {},
                               "clientInfo": {"name": "gregale-preview-qualification", "version": "1"}})

    def names():
        found, params = set(), {}
        for _ in range(20):
            catalog, _ = client.rpc("tools/list", params)
            found.update(t.get("name") for t in catalog["tools"])
            if not catalog.get("nextCursor"):
                return found
            params = {"cursor": catalog["nextCursor"]}
        raise release.QualificationError("catalog_pagination_limit")

    available = names()
    require(TOOLS - {SEARCH, HISTORY} <= available, "missing_hosted_tools")
    for name in (SEARCH, HISTORY):
        if name not in available and "gregale_find_tools" in available:
            call(client, "gregale_find_tools", query=name, limit=1)
            available = names()
        require(name in available, "missing_hosted_tools")
    identity = call(client, "gregale_context")
    require(identity["account"]["id"] == account and identity.get("read_only") is False
            and not identity.get("allowed_apps"), "unexpected_fixture_account")
    return client


def check_source(row, source, commit):
    require(row.get("operation_id") and row.get("repository_url", "").lower() == source.lower()
            and not row.get("pull_request") and row.get("commit_sha") == commit
            and row.get("visibility") == "internal" and row.get("framework") == os.environ.get("PREVIEW_FRAMEWORK", "fastapi")
            and row.get("preview_app") and row.get("check_path") == "/ready"
            and not row.get("production") and not row.get("activation"), "unexpected_private_release")


def check_proof(row, deployment):
    proof = row.get("proof") or {}
    require(row.get("verified") is True and proof.get("verified") is True
            and proof.get("commit_sha") == row["commit_sha"] and proof.get("deployment_id") == deployment
            and proof.get("root_slug") == row["preview_app"] and proof.get("checked_path") == "/ready"
            and proof.get("http_status") == 200, "exact_response_mismatch")
    # A historical proof is valid for recovery, never for a live canary.
    probe = row.get("verification") or {}
    require(probe.get("deployment_id") == deployment and probe.get("http_status") == 200,
            "fresh_probe_missing_or_mismatched")


def hosted(token, account, source, commit, report):
    require(token.startswith("gmcp_at_") and account and REPOSITORY.fullmatch(source)
            and release.SHA.fullmatch(commit), "fixture_or_oauth_missing", "blocked")
    report["phase"] = "discovery"
    first = connect(token, account)
    report["phase"] = "docs"
    for tool in (PLAN, LIST, CONTINUE):
        docs = call(first, SEARCH, query=tool, limit=3)
        require(not docs.get("stale") and any(hit.get("page") in {"pr-preview-create", "agents", "quickstart"}
                and tool in hit.get("snippet", "") for hit in docs["results"]), "first_preview_docs_missing")
    report["phase"] = "review"
    prior = call(first, LIST, source=source)["items"]
    require(len(prior) <= 1, "ambiguous_fixture", "blocked")
    row = prior[0] if prior else call(first, PLAN, repository_url=source, check_path="/ready")
    check_source(row, source, commit)
    original = row["operation_id"]
    report.update(fresh_submission=False, saved_proof_recovered=False, fresh_probe=False)
    if not row.get("deployment_id"):
        if prior:
            row = call(first, CONTINUE, operation_id=original)
            check_source(row, source, commit)
        if not row.get("deployment_id"):
            require(row["status"] == "review_required" and row["operation_id"] == original
                    and not row.get("missing_keys"), "fixture_not_ready", "blocked")
            report["phase"] = "submit"
            row = call(first, CONTINUE, operation_id=original, apply=True)
            report["fresh_submission"] = True
            check_source(row, source, commit)
    deployment = row.get("deployment_id") or ""
    require(DEPLOYMENT.fullmatch(deployment) and row["operation_id"] == original, "acceptance_missing")
    report.update(recovered_existing=bool(prior), phase="reconnect")
    # Discard the first client. Rediscover the operation via the new client.
    del first
    fresh = connect(token, account)
    found = call(fresh, LIST, source=source)["items"]
    require(len(found) == 1, "ambiguous_recovery")
    recovered = found[0]
    check_source(recovered, source, commit)
    require(recovered.get("deployment_id") == deployment and recovered["operation_id"] == original
            and recovered["preview_app"] == row["preview_app"], "recovery_mismatch")
    report.update(phase="verify", saved_proof_recovered=bool(recovered.get("proof")),
                  reconnected=True)
    deadline = time.monotonic() + 600
    while True:
        current = call(fresh, CONTINUE, operation_id=recovered["operation_id"], fresh_probe=True)
        check_source(current, source, commit)
        require(current.get("deployment_id") == deployment and current["operation_id"] == original and
                current["preview_app"] == row["preview_app"], "deployment_changed")
        if current["status"] == "verified":
            check_proof(current, deployment)
            report["fresh_probe"] = True
            break
        require(current["status"] in ("pending", "ready_for_verification")
                and time.monotonic() < deadline, "private_response_unverified")
        time.sleep(5)
    report["phase"] = "history"
    history = call(fresh, HISTORY, app=current["preview_app"], limit=2)
    items = history["items"]
    require(len(items) == 1 and not history.get("next_before") and items[0]["id"] == deployment
            and items[0].get("commit_sha") == commit, "unexpected_deployment_history")
    identity = f"{commit}\n{deployment}\n{current['preview_app']}\n/ready\n200"
    report.update(http_status=200, deployments=1, exact_release=True,
                  evidence_sha256=hashlib.sha256(identity.encode()).hexdigest())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=["channels", "hosted"])
    parser.add_argument("--release", required=True)
    args = parser.parse_args()
    report = {"phase": args.mode, "status": "failed"}
    try:
        require(release.TAG.fullmatch(args.release), "invalid_release_tag")
        report["release"] = args.release
        if args.mode == "channels":
            channels(args.release, report)
        else:
            hosted(*(os.getenv(key, "") for key in ("PREVIEW_OAUTH_TOKEN", "PREVIEW_ACCOUNT_ID",
                   "PREVIEW_REPOSITORY", "PREVIEW_COMMIT")), report)
        report["status"] = "passed"
    except release.QualificationError as exc:
        report.update(status=exc.status, reason=exc.code)
    except Exception:
        # HTTP errors and rejected tool calls may include credentials or source.
        report["reason"] = "qualification_step_failed"
    print(json.dumps(report, sort_keys=True))
    return 0 if report["status"] == "passed" else 1


if __name__ == "__main__":
    sys.exit(main())
