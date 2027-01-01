"""Runs one framework file through its real SDK: python test_agents.py claude_agent

A local server plays the model, so there is no model key and no billed call.
It refuses request fields that Claude Opus 5.6 refuses. The sandbox is a
temporary directory; with GREGALE_API_KEY set it is a real Gregale session.
"""

import asyncio
import contextlib
import importlib
import json
import os
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace

SOURCE = "print(sum(range(101)))\n"
STEPS = [
    ("write_file", {"path": "sum.py", "content": SOURCE}),
    ("read_file", {"path": "sum.py"}),
    ("run_command", {"command": "python3 sum.py && exit 3"}),
]
requests: list[dict] = []
refused: list[str] = []


def refusal(body):
    if body["model"] != "claude-opus-5-6":
        return f"model {body['model']}"
    for field in ("temperature", "top_p", "top_k"):
        if body.get(field) is not None:
            return f"{field} is not supported"
    if (body.get("thinking") or {}).get("type") in ("enabled", "disabled"):
        return "thinking can only be adaptive"
    if (body.get("tool_choice") or {}).get("type") in ("any", "tool"):
        return "forced tool_choice is not supported"
    if body["messages"][-1]["role"] == "assistant":
        return "prefill is not supported"


def reply(body):
    """The next step's tool call, or the last tool result as the answer."""
    blocks = [b for m in body["messages"] if isinstance(m["content"], list) for b in m["content"]]
    results = [b for b in blocks if b.get("type") == "tool_result"]
    names = [t["name"] for t in body.get("tools") or [] if "name" in t]
    if names and len(results) < len(STEPS):
        want, args = STEPS[len(results)]
        name = next(n for n in names if n.split("__")[-1] == want)
        return "tool_use", {"type": "tool_use", "id": f"toolu_{len(results)}", "name": name, "input": args}
    return "end_turn", {"type": "text", "text": "The sum is 5050." if "5050" in json.dumps(results) else "no result"}


class Model(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["content-length"])))
        if self.path.split("?")[0] != "/v1/messages":
            return self.send(404, "application/json", "{}")
        if why := refusal(body):
            refused.append(why)
            error = {"type": "error", "error": {"type": "invalid_request_error", "message": why}}
            return self.send(400, "application/json", json.dumps(error))
        if body.get("tools"):
            requests.append(body)
        stop, block = reply(body)
        message = {"id": "msg_1", "type": "message", "role": "assistant", "model": body["model"], "content": [],
                   "stop_reason": None, "stop_sequence": None, "usage": {"input_tokens": 1, "output_tokens": 1}}
        if not body.get("stream"):
            return self.send(200, "application/json", json.dumps({**message, "content": [block], "stop_reason": stop}))
        if stop == "tool_use":
            start, delta = {**block, "input": {}}, {"type": "input_json_delta", "partial_json": json.dumps(block["input"])}
        else:
            start, delta = {**block, "text": ""}, {"type": "text_delta", "text": block["text"]}
        events = [
            {"type": "message_start", "message": message},
            {"type": "content_block_start", "index": 0, "content_block": start},
            {"type": "content_block_delta", "index": 0, "delta": delta},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None}, "usage": {"output_tokens": 1}},
            {"type": "message_stop"},
        ]
        self.send(200, "text/event-stream", "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events))

    def send(self, status, kind, text):
        data = text.encode()
        self.send_response(status)
        self.send_header("content-type", kind)
        self.send_header("content-length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


@contextlib.contextmanager
def local_sandbox():
    """The two client calls the tools make, on a temporary directory."""
    from gregale_sandbox_e2b import CommandExitException, CommandResult

    with tempfile.TemporaryDirectory() as tmp:
        def run(command, cwd, timeout):
            assert cwd == "/workspace" and timeout == 120
            p = subprocess.run(["/bin/sh", "-c", command], cwd=tmp, capture_output=True, text=True, timeout=timeout)
            result = CommandResult(stdout=p.stdout, stderr=p.stderr, exit_code=p.returncode)
            if p.returncode:
                raise CommandExitException(result)
            return result

        yield SimpleNamespace(
            commands=SimpleNamespace(run=run),
            files=SimpleNamespace(read=lambda p: (Path(tmp) / p).read_text(), write=lambda p, text: (Path(tmp) / p).write_text(text)),
        )


def main():
    from sandbox_tools import open_sandbox

    server = ThreadingHTTPServer(("127.0.0.1", 0), Model)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    os.environ.update(
        ANTHROPIC_BASE_URL=f"http://127.0.0.1:{server.server_port}", ANTHROPIC_API_KEY="test",
        CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC="1", CREWAI_DISABLE_TELEMETRY="true", OTEL_SDK_DISABLED="true",
    )
    live = bool(os.environ.get("GREGALE_API_KEY"))
    agent = importlib.import_module(sys.argv[1])
    with open_sandbox() if live else local_sandbox() as sandbox:
        answer = asyncio.run(asyncio.wait_for(agent.ask("What is 1 + 2 + ... + 100?", sandbox), 90))
        assert sandbox.files.read("sum.py") == SOURCE
    assert not refused, refused
    assert "The sum is 5050." in answer, answer
    assert len(requests) == len(STEPS) + 1, len(requests)
    # Claude Code adds a placeholder tool of its own; nothing here runs locally.
    offered = sorted(t["name"].split("__")[-1] for t in requests[0]["tools"] if t["name"] != "DeferredToolPlaceholder")
    assert offered == ["read_file", "run_command", "write_file"], offered
    # A failing command reaches the model as an answer, with its output.
    last = json.dumps(requests[-1]["messages"])
    assert "exit code 3" in last and "5050" in last, last
    print(f"ok {sys.argv[1]} ({'Gregale session' if live else 'local sandbox'})")


if __name__ == "__main__":
    main()
