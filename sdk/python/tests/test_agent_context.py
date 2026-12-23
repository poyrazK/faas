import json
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer

import pytest

from gregale.preview import (
    AGENT_CONTEXT_HEADER,
    AGENT_CONTEXT_RUN_HEADER,
    AgentContextError,
    AIGatewayError,
    added_agent_context,
    agent_context,
    ai_gateway_headers,
)

FILES = "/v1/agent-context-packages/shop/versions/3"


@pytest.fixture
def api():
    calls = []
    answers = {
        f"GET {FILES}/index": {"markdown": "# shop"},
        f"GET {FILES}/files/knowledge/a%20b.md": "Hello",
        f"POST {FILES}/search": {"hits": [{"path": "k.md", "line": 4, "text": "Refunds take 5 days."}]},
        "POST /v1/agent-context-runs/task-1/needs": {"status": "open"},
        "POST /v1/agent-context-runs/task-1/outcome": {},
    }

    class Handler(BaseHTTPRequestHandler):
        def _serve(self):
            raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
            key = f"{self.command} {self.path}"
            calls.append((key, dict(self.headers), json.loads(raw) if raw else None))
            answer = answers.get(key)
            if self.path.startswith("/v1/agent-context-packages/moved/"):
                self.send_response(302)
                self.send_header("Location", f"http://127.0.0.1:{self.server.server_port}{FILES}/index")
                self.end_headers()
                return
            self.send_response(200 if answer is not None else 404)
            self.end_headers()
            answer = answer if answer is not None else {"code": "agent_context_not_found"}
            self.wfile.write((answer if isinstance(answer, str) else json.dumps(answer)).encode())

        do_GET = do_POST = _serve

        def log_message(self, *_args):
            pass

    server = HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    yield {"api_key": "k", "api_url": f"http://127.0.0.1:{server.server_port}/"}, calls
    server.shutdown()
    server.server_close()


def test_headers_name_the_package_and_run():
    assert agent_context("shop", run="task-1").headers() == {
        AGENT_CONTEXT_HEADER: "shop@live",
        AGENT_CONTEXT_RUN_HEADER: "task-1",
    }
    assert ai_gateway_headers(context="shop@3", context_run="task-1") == {
        AGENT_CONTEXT_HEADER: "shop@3",
        AGENT_CONTEXT_RUN_HEADER: "task-1",
    }
    for bad in ("", "Shop", "shop@0", "shop@latest", "shop@3\n"):
        with pytest.raises(AgentContextError):
            agent_context(bad)
        with pytest.raises(AIGatewayError):
            ai_gateway_headers(context=bad)
    for bad in ("", "a b", "a/b", "x" * 129):
        with pytest.raises(AgentContextError):
            agent_context("shop", run=bad)
        with pytest.raises(AIGatewayError):
            ai_gateway_headers(context_run=bad)


def test_added_agent_context_reads_the_response_header():
    added = added_agent_context({"x-gregale-agent-context": "shop@3;res=ctxres_1"})
    assert added and (added.name, added.version, added.resolution_id) == ("shop", 3, "ctxres_1")
    assert added_agent_context({}) is None


def test_tools_read_search_and_record_needs_under_the_run(api):
    options, calls = api
    context = agent_context("shop@3", run="task-1", **options)
    tools = {tool.name: tool for tool in context.tools()}
    assert tools["context_index"].run({}) == "# shop"
    assert tools["context_read"].run({"path": "knowledge/a b.md"}) == "Hello"
    assert tools["context_search"].run({"query": "refunds"}) == "k.md:4: Refunds take 5 days."
    assert "recorded for the owner" in tools["context_need"].run({"topic": "tax", "question": "Which rate?"})
    context.outcome("success", score=0.9)
    assert calls[-1][2] == {"result": "success", "score": 0.9}
    for _key, headers, _body in calls:
        sent = {name.lower(): value for name, value in headers.items()}
        assert sent[AGENT_CONTEXT_RUN_HEADER.lower()] == "task-1"
        assert sent["authorization"] == "Bearer k"
    assert "'k'" not in repr(context)


def test_refusals(api):
    options, calls = api
    context = agent_context("shop@4", **options)
    assert [tool.name for tool in context.tools()] == ["context_index", "context_read", "context_search"]
    with pytest.raises(AgentContextError, match="needs a run"):
        context.outcome("success")
    with pytest.raises(AgentContextError, match="path must be"):
        context.read("../secret")
    with pytest.raises(AgentContextError) as refused:
        context.index()
    assert (refused.value.status, refused.value.code) == (404, "agent_context_not_found")
    # The key does not follow a redirect.
    before = len(calls)
    with pytest.raises(AgentContextError):
        agent_context("moved", **options).index()
    assert len(calls) == before + 1
