"""Run repository Playwright tests with a deployment-bound CI browser grant."""

import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

ACTION_SOURCE = Path(__file__).resolve().parent
DEPLOYMENT_ID = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}")
SHA = re.compile(r"[0-9a-f]{40}")
TEST_PATH = re.compile(r"[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*\.(?:spec|test)\.(?:[cm]?[jt]s)")
TITLE = re.compile(r"[A-Za-z0-9][A-Za-z0-9 ._:/()-]{0,119}")
# Reserve time to publish the verdict before the 20-minute project grant expires.
PROJECT_BROWSER_BUDGET = 18 * 60


class BrowserCheckRejected(ValueError):
    pass


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_args, **_kwargs):
        return None


def request_json(url, *, body=None, bearer=None):
    headers = {"Accept": "application/json"}
    if bearer:
        headers["Authorization"] = f"Bearer {bearer}"
    if body is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(body).encode()
    request = urllib.request.Request(url, data=body, headers=headers)
    try:
        with urllib.request.build_opener(NoRedirect).open(request, timeout=15) as reply:
            return reply.status, json.loads(reply.read(65537))
    except urllib.error.HTTPError as error:
        with error:
            try:
                return error.code, json.loads(error.read(65537))
            except (ValueError, OSError):
                return error.code, {}


def trusted_url(value, *, base=False):
    url = urllib.parse.urlsplit(value)
    if url.username or url.password or not url.hostname or url.fragment and base:
        raise ValueError("invalid URL")
    if url.scheme != "https" and not (url.scheme == "http" and url.hostname in ("127.0.0.1", "localhost")):
        raise ValueError("invalid URL scheme")
    if base and (url.path not in ("", "/") or url.query):
        raise ValueError("invalid API base")
    return url


def exchange(request):
    oidc_url = os.environ["ACTIONS_ID_TOKEN_REQUEST_URL"]
    url = trusted_url(oidc_url)
    if url.fragment:
        raise ValueError("invalid OIDC URL")
    separator = "&" if url.query else "?"
    status, response = request_json(oidc_url + separator + "audience=gregale",
                                    bearer=os.environ["ACTIONS_ID_TOKEN_REQUEST_TOKEN"])
    if status != 200 or not isinstance(response.get("value"), str):
        raise ValueError("GitHub OIDC assertion unavailable")
    api = os.environ["GREGALE_API_BASE"].rstrip("/")
    trusted_url(api, base=True)
    return request_json(api + "/v1/auth/oidc/exchange", body={
        "provider": "github", "token": response["value"], "aud": "gregale",
        "app": os.environ["GREGALE_PREVIEW_PARENT"], "capability": "preview-browser-check",
        "browser_check": request,
    })


def deployment_event():
    if os.environ.get("GITHUB_EVENT_NAME") != "deployment_status":
        raise ValueError("requires a GitHub deployment_status event")
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())
    deployment = event["deployment"]
    payload = deployment["payload"]
    if isinstance(payload, str):
        payload = json.loads(payload)
    head = deployment["sha"]
    if event["deployment_status"]["state"] != "success":
        raise ValueError("requires a successful Gregale deployment")
    parent = os.environ["GREGALE_PREVIEW_PARENT"]
    task = deployment["task"]
    environment = deployment["environment"]
    deployment_id = payload["gregale_deployment_id"]
    provider_id = int(deployment["id"])
    if not DEPLOYMENT_ID.fullmatch(deployment_id) or not SHA.fullmatch(head) or provider_id <= 0:
        raise ValueError("invalid release identifiers")
    target = {"deployment_id": deployment_id, "github_deployment_id": provider_id}
    whole_preview = os.environ.get("GREGALE_WHOLE_PREVIEW_BROWSER") == "true"
    if task == "gregale-deploy" and (environment == "preview/" + parent or whole_preview and environment.startswith("preview/")):
        pr_number = int(payload["gregale_pr_number"])
        if pr_number <= 0:
            raise ValueError("invalid pull request number")
        target["pr_number"] = pr_number
        if whole_preview:
            target.update({"environment": True, "spec": os.environ["GREGALE_BROWSER_SPEC"]})
    elif task == "gregale-stage-browser" and environment == "production/" + parent:
        target["spec"] = os.environ["GREGALE_BROWSER_SPEC"]
    else:
        raise ValueError("requires the application's Gregale deployment")
    return head, target


def prepare_playwright():
    spec = os.environ["GREGALE_BROWSER_SPEC"]
    if (not TEST_PATH.fullmatch(spec) or any(part in (".", "..") for part in spec.split("/"))
            or not Path(spec).is_file() or not Path(spec).resolve().is_relative_to(Path.cwd())):
        return "Find Playwright spec"
    setup = [(["npm", "ci"], "Install repository dependencies", 240)]
    if not os.environ.get("GREGALE_BROWSER_EXECUTABLE"):
        setup.append(([str(playwright_binary()), "install", "--with-deps", "chromium"], "Install Chromium", 300))
    for command, title, timeout in setup:
        try:
            subprocess.run(command, check=True, timeout=timeout)
        except (OSError, subprocess.SubprocessError):
            return title
    return ""


def playwright_binary():
    return Path("node_modules/.bin/playwright").absolute()


def within_browser_budget(seconds, deadline):
    return seconds if deadline is None else min(seconds, deadline - time.monotonic())


def run_playwright(access, deployment, directory, workloads=None, spec_digest="", *, probe_path="/",
                   setup_result=None, deadline=None):
    observed = [] if workloads else ""
    if setup_result is None:
        setup_result = prepare_playwright()
    if setup_result:
        return observed, setup_result
    spec = os.environ["GREGALE_BROWSER_SPEC"]
    if spec_digest:
        try:
            matches_committed_spec = hashlib.sha256(Path(spec).read_bytes()).hexdigest() == spec_digest
        except OSError:
            matches_committed_spec = False
        if not matches_committed_spec:
            return observed, "Verify committed Playwright spec"
    # Allow 20 seconds for Chromium startup, plus redemption (10s) and a probe (15s) per workload.
    prepare_timeout = within_browser_budget(20 + 25 * (len(workloads) if workloads else 1), deadline)
    if prepare_timeout <= 0:
        return observed, "Verify exact workloads in Chromium"
    try:
        settings = {"accessURL": access, "deploymentID": deployment, "directory": directory,
                    "workloads": workloads, "parent": os.environ["GREGALE_PREVIEW_PARENT"],
                    "probePath": probe_path}
        probe = subprocess.run(["node", str(ACTION_SOURCE / "prepare.cjs")],
                               input=json.dumps(settings),
                               text=True, capture_output=True, timeout=prepare_timeout, check=True)
        if workloads:
            expected = sorted(w["deployment_id"] for w in workloads)
            prepared = json.loads(probe.stdout)
            if sorted(prepared) != expected:
                return observed, "Verify exact workloads in Chromium"
            observed = expected
        else:
            if probe.stdout != deployment:
                return observed, "Verify exact deployment in Chromium"
            observed = deployment
    except (OSError, ValueError, TypeError, subprocess.SubprocessError):
        return observed, "Verify exact workloads in Chromium"
    env = os.environ.copy()
    if workloads:
        env["GREGALE_PREVIEW_WORKLOAD_URLS"] = json.dumps(
            {w["parent_app"]: urllib.parse.urlunsplit((*trusted_url(w["access_url"])[:2], "", "", ""))
             for w in workloads}
        )
    test_timeout = within_browser_budget(480, deadline)
    if test_timeout <= 0:
        return observed, "Run Playwright spec"
    try:
        with tempfile.TemporaryDirectory(dir=directory) as result_dir:
            result_path = Path(result_dir).resolve() / "result.json"
            env["GREGALE_PLAYWRIGHT_RESULT"] = str(result_path)
            reporter = ACTION_SOURCE / "reporter.cjs"
            tests = subprocess.run(
                [str(playwright_binary()), "test", "--config", str(Path(directory) / "playwright.config.cjs"),
                 "--reporter", str(reporter), "--", re.escape("/" + spec) + "$"],
                stdout=subprocess.DEVNULL, env=env, timeout=test_timeout, check=False,
            )
            with result_path.open(encoding="utf-8") as result:
                verdict = json.loads(result.read(2048))
        if not isinstance(verdict, dict):
            return observed, "Run Playwright spec"
        if tests.returncode == 0 and verdict.get("passed") is True:
            return observed, ""
        title = verdict.get("first_failure")
        return observed, title if isinstance(title, str) and TITLE.fullmatch(title) else "Run Playwright spec"
    except (OSError, ValueError, subprocess.SubprocessError):
        return observed, "Run Playwright spec"


def mask_access_url(access):
    url = trusted_url(access)
    if url.scheme != "https" or url.path != "/.well-known/gregale/preview-browser" or url.query or not re.fullmatch(r"[0-9a-f]{64}", url.fragment):
        raise ValueError("Gregale returned invalid browser access")
    print("::add-mask::" + url.fragment, flush=True)


def validate_workload_access(grant, identity, request):
    workloads = grant.get("workload_access", [])
    planned = identity.get("workloads", [])
    check_id = identity.get("id", "")
    if not DEPLOYMENT_ID.fullmatch(check_id) or not workloads or len(workloads) != len(planned):
        raise ValueError("Gregale did not grant access to the preview workloads")
    fields = ("parent_app", "preview", "deployment_id", "commit_sha")
    selected = {tuple(w.get(field) for field in fields) for w in workloads}
    expected = {tuple(w.get(field) for field in fields) for w in planned}
    grant_ids = {w.get("deployment_id") for w in workloads}
    if (len(grant_ids) != len(workloads) or selected != expected or request["deployment_id"] not in grant_ids
            or identity.get("spec_sha256", "") not in ("", request.get("spec_sha256", ""))):
        raise ValueError("Gregale returned an inconsistent workload selection")
    for workload in workloads:
        mask_access_url(workload["access_url"])
    return workloads


def superseded_preview_check(request, status, response):
    return (status == 409 and bool(request.get("pr_number")) and isinstance(response, dict)
            and response.get("code") == "preview_browser_check_superseded")


def main():
    head, request = deployment_event()
    runner_options = {}
    if request.get("environment"):
        digest = committed_spec_digest(head, request["spec"])
        if digest:
            request["spec_sha256"] = digest
        # Installation can take nine minutes. Do it before requesting access
        # so the project grant is available for every workload and the spec.
        runner_options["setup_result"] = prepare_playwright()
        runner_options["deadline"] = time.monotonic() + PROJECT_BROWSER_BUDGET
    status, grant = exchange(request)
    if superseded_preview_check(request, status, grant):
        print("A newer preview or browser check replaced this check.")
        return 0
    if status == 409 and request.get("pr_number") and isinstance(grant, dict) and grant.get("code") in (
            "preview_not_ready", "preview_verification_target_changed"):
        print("This event no longer selects a ready PR preview.")
        return 0
    if status == 409:
        raise BrowserCheckRejected("Gregale rejected the browser check before Playwright ran. Inspect the deployment and its required spec.")
    deployment = request["deployment_id"]
    identity = grant.get("check", {})
    access = grant.get("access_url", "")
    if status != 200 or identity.get("deployment_id") != deployment or identity.get("commit_sha") != head:
        raise ValueError("Gregale did not grant access to the exact preview")
    if not request.get("pr_number") and identity.get("outcome") == "passed":
        run_id = os.environ.get("GITHUB_RUN_ID")
        if (access or identity.get("observed_deployment_id") != deployment
                or not run_id or identity.get("workflow_run_id") != run_id):
            raise BrowserCheckRejected("Gregale did not confirm a prior browser check for this workflow and deployment.")
        write_summary(f"Browser check already passed for deployment {deployment} at {head}.")
        return 0
    workloads = None
    if request.get("environment"):
        workloads = validate_workload_access(grant, identity, request)
    else:
        mask_access_url(access)
    with tempfile.TemporaryDirectory(prefix="gregale-playwright-", dir=os.environ.get("RUNNER_TEMP")) as directory:
        observed, failure = run_playwright(access, deployment, directory, workloads, request.get("spec_sha256", ""),
                                           probe_path=grant.get("probe_path", "/"), **runner_options)
    request.update({"outcome": "failed" if failure else "passed", "first_failure": failure})
    if workloads:
        request.update({"check_id": identity["id"], "observed_workloads": observed})
    else:
        request["observed_deployment_id"] = observed
    status, result = exchange(request)
    if superseded_preview_check(request, status, result):
        print("A newer preview or browser check replaced this check.")
        return 0
    if status != 200 or result.get("check", {}).get("outcome") != request["outcome"]:
        raise BrowserCheckRejected("Gregale did not record the browser check for the selected deployment.")
    summary = f"Browser check {request['outcome']} for deployment {deployment} at {head}."
    if workloads:
        releases = ", ".join(w["parent_app"] + " " + w["deployment_id"] for w in workloads)
        summary = f"Browser check {identity['id']} {request['outcome']} at {head}. Workload releases: {releases}."
    if failure:
        summary += f" First failure: {failure}."
    write_summary(summary)
    return 1 if failure else 0


def write_summary(summary):
    print(summary)
    if path := os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(path, "a", encoding="utf-8") as output:
            output.write(summary + "\n")


def committed_spec_digest(head, spec):
    if len(spec) > 240 or not TEST_PATH.fullmatch(spec) or any(part in (".", "..") for part in spec.split("/")):
        return ""
    try:
        result = subprocess.run(["git", "cat-file", "blob", f"{head}:{spec}"],
                                capture_output=True, timeout=10, check=True)
        return hashlib.sha256(result.stdout).hexdigest()
    except (OSError, subprocess.SubprocessError):
        return ""


if __name__ == "__main__":
    try:
        sys.exit(main())
    except BrowserCheckRejected as error:
        sys.exit(str(error))
    except (KeyError, OSError, TypeError, ValueError):
        sys.exit("Could not complete Gregale's browser check. Check the workflow and GitHub binding.")
