"""Stand-in model server for TestMetalAgentRunWorkspace.

Answers the OpenAI Responses and Anthropic Messages APIs with a fixed reply
and prints one line per request: which of the conversation's marks it held.
"""
import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MARKS = ("FIRSTWORD", "MODELREPLY", "SECONDWORD")
LOG = open(sys.argv[2], "a", encoding="utf-8")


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
        if "responses" in self.path:
            item = {"type": "message", "role": "assistant", "id": "m1", "status": "completed",
                    "content": [{"type": "output_text", "text": text, "annotations": []}]}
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
            self.sse([{"type": "message_start", "message": message},
                      {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}},
                      {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": text}},
                      {"type": "content_block_stop", "index": 0},
                      {"type": "message_delta", "delta": {"stop_reason": "end_turn", "stop_sequence": None}, "usage": {"output_tokens": 1}},
                      {"type": "message_stop"}])
        else:
            self.json({})


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
