"""Stand-in model server for TestMetalAgentRunWorkspace.

Answers the OpenAI Responses and Anthropic Messages APIs with a fixed reply
and prints one line per request: which of the conversation's marks it held.
With a third argument, a shell command, it first asks the harness to run that
command with its own shell tool.
"""
import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MARKS = ("FIRSTWORD", "MODELREPLY", "SECONDWORD")
LOG = open(sys.argv[2], "a", encoding="utf-8")
COMMAND = sys.argv[3] if len(sys.argv) > 3 else ""


def conversation(raw):
    """The request's items: Responses input, or Messages content blocks."""
    body = json.loads(raw or "{}")
    for item in body.get("input") or body.get("messages") or []:
        if isinstance(item, dict):
            yield item
            if isinstance(item.get("content"), list):
                yield from (c for c in item["content"] if isinstance(c, dict))


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def send(self, kind, body):
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def sse(self, events):
        self.send("text/event-stream", "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events).encode())

    def json(self, value):
        self.send("application/json", json.dumps(value).encode())

    def do_HEAD(self):
        self.send("application/json", b"")

    def do_GET(self):
        self.json({"data": [], "models": []})

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode("utf-8", "ignore")
        LOG.write("REQUEST " + self.path.split("?")[0] + " " + ",".join(m for m in MARKS if m in raw) + "\n")
        LOG.flush()
        text = "MODELREPLY done"
        # Side requests, such as a title for the conversation, offer no shell.
        done = [item for item in conversation(raw) if item.get("type") in ("tool_result", "custom_tool_call_output")]
        for item in done if COMMAND else []:
            LOG.write("TOOL " + json.dumps(item)[:1000] + "\n")
            LOG.flush()
        # Once per turn: a run whose result was refused gets a second one.
        ask = COMMAND and len(done) < (2 if "was not accepted" in raw else 1)
        call = str(len(done) + 1)
        if "responses" in self.path:
            item = {"type": "message", "role": "assistant", "id": "m1", "status": "completed",
                    "content": [{"type": "output_text", "text": text, "annotations": []}]}
            if ask and "exec_command" in raw:
                script = f"text(JSON.stringify(await tools.exec_command({json.dumps({'cmd': COMMAND})})))"
                item = {"type": "custom_tool_call", "id": "ctc_" + call, "call_id": "c" + call, "name": "exec", "namespace": "functions", "input": script}
            usage = {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2,
                     "input_tokens_details": {"cached_tokens": 0}, "output_tokens_details": {"reasoning_tokens": 0}}
            self.sse([{"type": "response.created", "response": {"id": "r1"}},
                      {"type": "response.output_item.done", "output_index": 0, "item": item},
                      {"type": "response.completed", "response": {"id": "r1", "output": [item], "usage": usage}}])
        elif "count_tokens" in self.path:
            self.json({"input_tokens": 1})
        elif "messages" in self.path:
            body = json.loads(raw)
            message = {"id": "msg_1", "type": "message", "role": "assistant", "model": body.get("model", "x"), "content": [],
                       "stop_reason": None, "stop_sequence": None, "usage": {"input_tokens": 1, "output_tokens": 1}}
            if not body.get("stream"):
                self.json({**message, "content": [{"type": "text", "text": text}], "stop_reason": "end_turn"})
                return
            block, delta, stop = {"type": "text", "text": ""}, {"type": "text_delta", "text": text}, "end_turn"
            shell = next((t["name"] for t in body.get("tools", []) if t.get("name") in ("Bash", "bash")), None)
            if ask and shell:
                block = {"type": "tool_use", "id": "toolu_" + call, "name": shell, "input": {}}
                delta = {"type": "input_json_delta", "partial_json": json.dumps({"command": COMMAND, "description": "check the repository"})}
                stop = "tool_use"
            self.sse([{"type": "message_start", "message": message},
                      {"type": "content_block_start", "index": 0, "content_block": block},
                      {"type": "content_block_delta", "index": 0, "delta": delta},
                      {"type": "content_block_stop", "index": 0},
                      {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None}, "usage": {"output_tokens": 1}},
                      {"type": "message_stop"}])
        else:
            self.json({})


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
