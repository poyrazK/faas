"""Private helper for a trusted app running behind the workload relay."""
import json
import os
from urllib.request import HTTPRedirectHandler, Request, build_opener
from uuid import UUID


class _NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


class TaskCanary:
    def __init__(self, rollout, task, *, url=None, send=None):
        origin = (url or os.environ["GREGALE_OUTBOUND_URL"]).rstrip("/")
        self.base = f"{origin}/ai-rollouts/{UUID(rollout)}/tasks/{UUID(task)}"
        self.send = send or build_opener(_NoRedirect).open

    def _request(self, suffix, method="PUT", body=None):
        request = Request(self.base + suffix, method=method,
                          headers={"Content-Type": "application/json"},
                          data=json.dumps(body).encode() if body is not None else None)
        with self.send(request, timeout=60) as response:
            return None if response.status == 204 else json.load(response)

    def receipt(self):
        return self._request("", "GET")

    def enroll(self):
        return self._request("")

    def call(self, variables):
        return self._request("/call", "POST", {"variables": variables})

    def outcome(self, event, passed):
        data = {"event_id": str(UUID(event)), "status": "failed"}
        if passed is not None:
            data.update(status="completed", quality_passed=passed)
        self._request("/outcome", body=data)
