"""Adapt the generated GitHub workflow for the dedicated FastAPI fixture."""

import argparse
import json
from pathlib import Path
import re
from urllib.parse import urlsplit

FAIL_FIRST = '''          if [ "$GITHUB_RUN_ATTEMPT" = 1 ]; then
            echo "Intentional fixture failure on the first attempt" >&2
            exit 1
          fi
'''


def prepare(workflow, api, apps_domain):
    workflow, inputs = re.subn(r"(?m)^( +api-base: ).+$", lambda m: m[1] + api, workflow)
    workflow, reports = re.subn(
        r"(?m)^( +REPORT_URL: )https://[^/]+/v1/auth/oidc/exchange$",
        lambda m: m[1] + api + "/v1/auth/oidc/exchange",
        workflow,
    )
    workflow, urls = re.subn(r"(?m)^( +APPS_DOMAIN: ).+$", lambda m: m[1] + apps_domain, workflow)
    if (inputs, reports, urls) != (1, 2, 1):
        raise ValueError("generate the workflow using --verify-production /ready --after-production-verified")
    if FAIL_FIRST in workflow:
        return workflow
    workflow, steps = re.subn(
        r"(?m)(^      - name: Smoke test production\n(?:(?!^      - ).*\n)*?^        run: \|\n)",
        lambda m: m[1] + FAIL_FIRST,
        workflow,
    )
    if steps != 1:
        raise ValueError("could not find the generated production smoke step")
    return workflow


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("workflow", type=Path)
    parser.add_argument("--api", required=True)
    parser.add_argument("--apps-domain", required=True)
    parser.add_argument("--app", required=True)
    args = parser.parse_args()
    endpoint = urlsplit(args.api)
    if (
        endpoint.scheme != "https" or not endpoint.hostname or endpoint.username
        or endpoint.password or endpoint.query or endpoint.fragment or endpoint.path
        or endpoint.hostname in {"api.gregale.dev", "api.gregale.app"}
    ):
        parser.error("use an HTTPS staging API origin")
    if not re.fullmatch(r"[a-z0-9.-]+", args.apps_domain):
        parser.error("use the staging apps domain")
    if not re.fullmatch(r"[a-z][a-z0-9-]{1,30}[a-z0-9]", args.app):
        parser.error("use the dedicated app slug")
    workflow = prepare(args.workflow.read_text(), args.api, args.apps_domain)
    args.workflow.write_text(workflow)
    marker = args.workflow.parents[2] / "gregale-fastapi-release-fixture.json"
    marker.write_text(json.dumps({"app": args.app, "api": args.api}, indent=2) + "\n")


if __name__ == "__main__":
    main()
