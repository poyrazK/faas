"""Verify one GitHub PR preview through Gregale's scoped control-plane routes."""

import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


APP_SLUG = re.compile(r"[a-z0-9][a-z0-9-]{1,38}[a-z0-9]")
HEAD_SHA = re.compile(r"[0-9a-f]{40}")
DEPLOYMENT_ID = re.compile(r"(?:[0-9a-f]{32}|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})")
PREVIEW_URL = re.compile(r"https://[a-zA-Z0-9.-]+(?::[0-9]+)?/?")


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = urllib.request.build_opener(NoRedirect)


class CheckFailed(Exception):
    def __init__(self, message, status="failed"):
        super().__init__(message)
        self.status = status


def request_json(url, bearer="", body=None, timeout=10):
    headers = {"Accept": "application/json"}
    if bearer:
        headers["Authorization"] = "Bearer " + bearer
    if body is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(body).encode()
    req = urllib.request.Request(url, data=body, headers=headers)
    try:
        with OPENER.open(req, timeout=timeout) as reply:
            data = reply.read(1024 * 1024 + 1)
            if len(data) > 1024 * 1024:
                raise CheckFailed("The Gregale verification response exceeded its size limit.")
            value = json.loads(data)
            if not isinstance(value, dict):
                raise CheckFailed("The verification service returned an invalid response.")
            return reply.status, value
    except urllib.error.HTTPError as error:
        with error:
            return error.code, {}
    except (urllib.error.URLError, TimeoutError):
        return 0, {}
    except (ValueError, UnicodeError):
        raise CheckFailed("The verification service returned an invalid response.") from None


def trusted_url(url, *, base=False):
    parts = urllib.parse.urlsplit(url)
    loopback = parts.hostname in ("localhost", "127.0.0.1", "::1")
    return (
        (parts.scheme == "https" or (parts.scheme == "http" and loopback))
        and parts.hostname and parts.username is None and not parts.fragment
        and (not base or (parts.path in ("", "/") and not parts.query))
    )


def exchange(api_base, parent, capability, scope):
    oidc_url = os.environ.get("ACTIONS_ID_TOKEN_REQUEST_URL", "")
    request_token = os.environ.get("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
    if not request_token or not trusted_url(oidc_url):
        raise CheckFailed("GitHub OIDC is unavailable. Grant id-token: write to this pull_request job.")
    separator = "&" if urllib.parse.urlsplit(oidc_url).query else "?"
    status, assertion = request_json(oidc_url + separator + "audience=gregale", request_token)
    jwt = assertion.get("value")
    if status != 200 or not isinstance(jwt, str) or not jwt:
        raise CheckFailed("Could not obtain the GitHub OIDC assertion.")
    status, response = request_json(api_base + "/v1/auth/oidc/exchange", body={
        "provider": "github", "token": jwt, "aud": "gregale", "app": parent, "capability": capability,
    })
    bearer = response.get("bearer", "")
    expires = response.get("expires_in")
    if (
        status != 200 or response.get("scopes") != [scope]
        or not re.fullmatch(r"fp_oidc_[0-9a-f]{48}", bearer)
        or type(expires) is not int or expires <= 0
    ):
        raise CheckFailed(f"Gregale did not issue a scoped {capability} bearer. Check the app's GitHub binding.")
    return bearer, time.monotonic() + max(1, expires - 30)


def deployment_link(api_base, member, receipt):
    slug = member.get("slug", "")
    deployment_id = member.get("deployment_id", "")
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]{1,61}[a-z0-9]", slug) or not DEPLOYMENT_ID.fullmatch(deployment_id):
        return
    receipt["deployment-id"] = deployment_id
    dashboard = urllib.parse.urlsplit(api_base).netloc.removeprefix("api.")
    preview_url = (member.get("links") or {}).get("url", "")
    if isinstance(preview_url, str) and PREVIEW_URL.fullmatch(preview_url):
        preview = urllib.parse.urlsplit(preview_url).netloc
        if preview.startswith(slug + "."):
            dashboard = preview.removeprefix(slug + ".")
    receipt["deployment-url"] = f"https://{dashboard}/dashboard/apps/{slug}/deployments/{deployment_id}"


def review_link(value, slug, deployment_id, head):
    if not isinstance(value, str) or not value:
        return ""
    parts = urllib.parse.urlsplit(value)
    path = f"/dashboard/apps/{slug}/deployments/{deployment_id}"
    if (
        re.fullmatch(r"https://[a-zA-Z0-9.-]+(?::[0-9]+)?", f"{parts.scheme}://{parts.netloc}")
        and parts.path == path and parts.query in ("", f"preview_head={head}")
        and parts.fragment == "preview-response"
        and value == parts.geturl()
    ):
        return value
    return ""


def wait_ready(api_base, route, parent, repository, pr, root, head, seconds, receipt):
    deadline = time.monotonic() + seconds
    token, refresh_at = "", 0
    while time.monotonic() < deadline:
        if time.monotonic() >= refresh_at:
            token, refresh_at = exchange(api_base, parent, "preview-read", "previews:read")
        status, env = request_json(api_base + route + "/environment", token)
        if status == 200:
            if (
                env.get("root_slug") != root or env.get("pr_number") != pr
                or env.get("repo_full_name", "").casefold() != repository.casefold()
            ):
                raise CheckFailed("Gregale returned a preview for a different pull request.")
            if env.get("phase") == "closed":
                raise CheckFailed("The pull request preview closed before verification.", "superseded")
            if env.get("commit_sha") == head:
                members = env.get("members", [])
                root_member = next((member for member in members if member.get("slug") == root), {})
                if env.get("phase") == "failed":
                    failed = next((member for member in members if member.get("deployment_status") == "failed"), root_member)
                    deployment_link(api_base, failed, receipt)
                    raise CheckFailed("The preview failed to deploy at this commit.")
                if env.get("phase") == "live" and env.get("ready") is True:
                    deployment_link(api_base, root_member, receipt)
                    if "deployment-id" not in receipt:
                        raise CheckFailed("The ready preview did not identify its deployment.")
                    return root_member
        elif status not in (0, 404, 408, 429, 500, 502, 503, 504):
            raise CheckFailed(f"Could not read the pull request preview (HTTP {status}).")
        time.sleep(max(0, min(5, deadline - time.monotonic())))
    raise CheckFailed("Timed out waiting for a ready preview at the exact PR head.", "timeout")


def verify(event, receipt):
    api_base = os.environ.get("PREVIEW_API_BASE", "https://api.gregale.dev").rstrip("/")
    parent = os.environ.get("PREVIEW_PARENT_APP", "")
    path = os.environ.get("PREVIEW_CHECK_PATH", "/")
    timeout = int(os.environ.get("PREVIEW_WAIT_TIMEOUT", "900"))
    if not trusted_url(api_base, base=True) or not APP_SLUG.fullmatch(parent):
        raise CheckFailed("A valid Gregale API base URL and parent app slug are required.")
    if (
        not path.startswith("/") or path.startswith("//") or len(path.encode()) > 2048
        or any(char in path for char in ("\\", "#")) or re.search(r"[\x00-\x1f\x7f-\x9f]", path)
    ):
        raise CheckFailed("The check needs an app-relative GET path such as /healthz.")
    if not 1 <= timeout <= 900:
        raise CheckFailed("The wait timeout must be between 1 and 900 seconds.")
    pr = event["number"]
    pull = event["pull_request"]
    repository = event["repository"]["full_name"]
    head = pull["head"]["sha"]
    if (
        os.environ.get("GITHUB_EVENT_NAME") != "pull_request" or type(pr) is not int or pr <= 0
        or pull["head"]["repo"]["full_name"].casefold() != repository.casefold()
        or not HEAD_SHA.fullmatch(head)
    ):
        raise CheckFailed("Verification needs a same-repository pull_request event with a full head SHA.")
    root = f"pr-{pr}-{parent}"
    if len(root) > 63:
        raise CheckFailed("The recorded preview slug exceeds one DNS label.")
    receipt["commit-sha"] = head
    route = "/v1/preview/" + root
    print(f"Waiting for PR #{pr} at {head}.", flush=True)
    member = wait_ready(api_base, route, parent, repository, pr, root, head, timeout, receipt)
    token, _ = exchange(api_base, parent, "preview-verify", "previews:verify")
    status, result = request_json(
        api_base + route + "/verify", token,
        {"parent_app": parent, "commit_sha": head, "path": path, "deployment_id": receipt["deployment-id"]},
        timeout=30,
    )
    if status == 409:
        raise CheckFailed("The preview target changed or stopped being ready during verification.", "superseded")
    if status != 200:
        raise CheckFailed(f"Gregale could not verify the deployment (HTTP {status or 'unavailable'}).")
    deployment_id = result.get("deployment_id", "")
    http_status = result.get("http_status")
    if (
        result.get("commit_sha") != head or result.get("root_slug") != root
        or deployment_id != receipt["deployment-id"]
        or type(http_status) is not int or not 200 <= http_status <= 599
        or result.get("verified") is not (http_status < 300)
    ):
        raise CheckFailed("Gregale did not return proof for this preview and commit.")
    receipt["http-status"] = http_status
    preview_url = (member.get("links") or {}).get("url", "")
    if PREVIEW_URL.fullmatch(preview_url):
        receipt["preview-url"] = preview_url
    if http_status >= 300:
        raise CheckFailed(f"The application route returned HTTP {http_status}.")
    if url := review_link(result.get("review_url"), root, deployment_id, head):
        receipt["review-url"] = url


def publish(receipt, message):
    if output := os.environ.get("GITHUB_OUTPUT"):
        with open(output, "a", encoding="utf-8") as stream:
            for key, value in receipt.items():
                print(f"{key}={value}", file=stream)
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        lines = ["### Gregale preview verification", "", message, ""]
        for key, label in (("commit-sha", "Commit"), ("deployment-id", "Deployment"), ("http-status", "HTTP status")):
            if key in receipt:
                lines.append(f"- {label} `{receipt[key]}`")
        for key, label in (("review-url", "Open verified deployment"), ("deployment-url", "Deployment and logs")):
            if key in receipt:
                lines.append(f"- [{label}]({receipt[key]})")
        with open(summary, "a", encoding="utf-8") as stream:
            print("\n".join(lines), file=stream)


def main():
    receipt = {}
    try:
        event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
        verify(event, receipt)
    except CheckFailed as err:
        message = str(err)
        receipt["status"] = err.status
    except (KeyError, TypeError, ValueError, AttributeError, OSError):
        message = "Could not read the pull request event, Action inputs, or Gregale response."
        receipt["status"] = "failed"
    else:
        message = "The application response was verified."
        receipt["status"] = "verified"
    publish(receipt, message)
    print(message if receipt["status"] == "verified" else f"::error::{message}")
    return 0 if receipt["status"] == "verified" else 1


if __name__ == "__main__":
    sys.exit(main())
