import io
import json
from urllib.error import HTTPError

import pytest

from faas_sdk.preview.issues import IssueReporter


class _Response:
    def __init__(self, status, body=b"{}"):
        self.status = status
        self._body = body

    def read(self, limit=-1):
        return self._body

    def __enter__(self):
        return self

    def __exit__(self, *args):
        pass


def test_reporter_without_token_uses_issues_workload_token(monkeypatch):
    monkeypatch.delenv("GREGALE_ISSUE_TOKEN", raising=False)
    minted = []
    sent = []

    class Identity:
        def open(self, url, timeout):
            assert "audience=gregale%3Aissues" in url
            minted.append(url)
            return _Response(200, json.dumps({"access_token": f"jwt-{len(minted)}", "expires_in": 300}).encode())

    class Ingest:
        def open(self, request, timeout):
            sent.append(request.get_header("Authorization"))
            if len(sent) == 1:
                raise HTTPError(request.full_url, 401, "expired", {}, io.BytesIO(b""))
            return _Response(202)

    reporter = IssueReporter(
        "http://localhost", "exports", identity_endpoint="http://127.0.0.1:9/token", timeout=1.0
    )
    reporter._workload_tokens._opener = Identity()
    reporter._opener = Ingest()
    try:
        assert reporter.capture_exception(ValueError("boom"))
        assert reporter.flush(timeout=5)
        assert sent == ["Bearer jwt-1", "Bearer jwt-2"]
    finally:
        reporter.close(timeout=0)


def test_reporter_outside_gregale_still_needs_a_token(monkeypatch):
    monkeypatch.delenv("GREGALE_ISSUE_TOKEN", raising=False)
    monkeypatch.delenv("FAAS_WORKLOAD_IDENTITY_ENDPOINT", raising=False)
    with pytest.raises(ValueError, match="issue ingest token"):
        IssueReporter("http://localhost", "exports")
    with pytest.raises(ValueError, match="issue ingest token"):
        IssueReporter("http://localhost", "exports", "sk_live_x")
    monkeypatch.setenv("GREGALE_ISSUE_TOKEN", "g_issue_from_env")
    IssueReporter("http://localhost", "exports").close(timeout=0)
