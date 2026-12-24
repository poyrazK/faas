"""Stand-in model server for TestMetalAgentRunRewind.

Answers the OpenAI Responses and Anthropic Messages APIs like a model that
takes STEPS steps, each writing one file with the harness's own tool, and
then finishes. Before it answers a step it stops the harness, copies the
directories named on the command line into a checkpoint, and lets the harness
go on: what a rewind to that step would start from.

A conversation that holds SECONDWORD, the rewind's new instruction, is
finished at once. Each request prints the marks and tool results it held.

usage: agent_step_stub.py PORT LOG [CHECKPOINT_DIR NAME=DIR...]
"""
import json
import os
import shutil
import signal
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

STEPS = 3
MARKS = ("FIRSTWORD", "SECONDWORD")
LOG = open(sys.argv[2], "a", encoding="utf-8")
CHECKPOINTS = sys.argv[3] if len(sys.argv) > 3 else ""
DIRS = [arg.split("=", 1) for arg in sys.argv[4:]]
LOCK = threading.Lock()


def log(line):
    LOG.write(line + "\n")
    LOG.flush()


def state(pid):
    try:
        with open(f"/proc/{pid}/stat", encoding="utf-8") as f:
            return f.read().rsplit(")", 1)[1].split()[0]
    except OSError:
        return ""


def others():
    """Every process of this user but this server and the script that began it."""
    keep = {os.getpid(), os.getppid()}
    for name in os.listdir("/proc"):
        try:
            if name.isdigit() and int(name) not in keep and os.stat(f"/proc/{name}").st_uid == os.getuid():
                yield int(name)
        except OSError:
            pass


def freeze():
    """Stops the harness and everything it started, also what starts meanwhile."""
    stopped = set()
    while True:
        running = [p for p in others() if state(p) not in ("T", "Z", "")]
        if not running:
            return stopped
        for pid in running:
            try:
                os.kill(pid, signal.SIGSTOP)
                stopped.add(pid)
            except OSError:
                pass
        time.sleep(0.0005)


def checkpoint(step):
    target = os.path.join(CHECKPOINTS, str(step))
    if not CHECKPOINTS or os.path.exists(target):
        return
    begun = time.monotonic()
    stopped = freeze()
    frozen = time.monotonic()
    try:
        for name, source in DIRS:
            if os.path.isdir(source):
                shutil.copytree(source, os.path.join(target, name), symlinks=True)
    finally:
        for pid in stopped:
            try:
                os.kill(pid, signal.SIGCONT)
            except OSError:
                pass
    log(f"CHECKPOINT {step} stopped {len(stopped)} in {(frozen - begun) * 1000:.1f} ms, copied in {(time.monotonic() - frozen) * 1000:.1f} ms")


def tool_results(body):
    """The tool results the conversation holds, in order: call ID and text."""
    found = [(i["call_id"], i.get("output")) for i in body.get("input", []) if i.get("type") in ("function_call_output", "custom_tool_call_output")]
    for message in body.get("messages", []):
        if isinstance(message.get("content"), list):
            found += [(c["tool_use_id"], c.get("content")) for c in message["content"] if c.get("type") == "tool_result"]
    return found


def tools(body):
    """The tools the request offers. Codex sends them as an input item, grouped
    in namespaces."""
    offered = list(body.get("tools", []))
    for item in body.get("input", []):
        if item.get("type") == "additional_tools":
            offered += item["tools"]
    return offered + [nested for t in offered if t.get("type") == "namespace" for nested in t["tools"]]


def tool_call(body, step):
    """The harness's own way to write /work/step<N>."""
    path, text = f"{os.getcwd()}/step{step}", f"step {step}\n"
    names = {t.get("name") for t in tools(body)}
    shell = f"echo step {step} > {path}"
    for name, args in (("Write", {"file_path": path, "content": text}), ("write", {"filePath": path, "content": text}),
                       ("exec", f"text(await tools.exec_command({json.dumps({'cmd': shell})}))")):
        if name in names:
            return name, args
    raise SystemExit(f"no tool to write a file with among {sorted(map(str, names))}")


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
        if "count_tokens" in self.path:
            self.json({"input_tokens": 1})
            return
        if "responses" not in self.path and "messages" not in self.path:
            self.json({})
            return
        body = json.loads(raw)
        step, call = 0, None
        if tools(body):  # not a title or summary request
            results = tool_results(body)
            step = len(results) + 1
            log(f"REQUEST {','.join([m for m in MARKS if m in raw] + [call for call, _ in results])}")
            if results:
                log(f"RESULT {results[-1][0]} {json.dumps(results[-1][1])[:400]}")
            if "SECONDWORD" not in raw:
                with LOCK:
                    checkpoint(step)
                if step <= STEPS:
                    call = tool_call(body, step)
        if "responses" in self.path:
            self.answer_responses(step, call)
        else:
            self.answer_messages(body, step, call)

    def answer_responses(self, step, call):
        item = {"type": "message", "role": "assistant", "id": "m1", "status": "completed",
                "content": [{"type": "output_text", "text": "done", "annotations": []}]}
        if call:
            item = {"type": "custom_tool_call", "id": f"f{step}", "call_id": f"call{step}", "namespace": "functions", "name": call[0],
                    "input": call[1], "status": "completed"}
        usage = {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2,
                 "input_tokens_details": {"cached_tokens": 0}, "output_tokens_details": {"reasoning_tokens": 0}}
        self.sse([{"type": "response.created", "response": {"id": f"r{step}"}},
                  {"type": "response.output_item.done", "output_index": 0, "item": item},
                  {"type": "response.completed", "response": {"id": f"r{step}", "output": [item], "usage": usage}}])

    def answer_messages(self, body, step, call):
        message = {"id": f"msg_{step}", "type": "message", "role": "assistant", "model": body.get("model", "x"), "content": [],
                   "stop_reason": None, "stop_sequence": None, "usage": {"input_tokens": 1, "output_tokens": 1}}
        block, delta, stop = {"type": "text", "text": ""}, {"type": "text_delta", "text": "done"}, "end_turn"
        if call:
            block = {"type": "tool_use", "id": f"call{step}", "name": call[0], "input": {}}
            delta, stop = {"type": "input_json_delta", "partial_json": json.dumps(call[1])}, "tool_use"
        if not body.get("stream"):
            self.json({**message, "content": [{**block, "input": call[1]} if call else {"type": "text", "text": "done"}], "stop_reason": stop})
            return
        self.sse([{"type": "message_start", "message": message},
                  {"type": "content_block_start", "index": 0, "content_block": block},
                  {"type": "content_block_delta", "index": 0, "delta": delta},
                  {"type": "content_block_stop", "index": 0},
                  {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None}, "usage": {"output_tokens": 1}},
                  {"type": "message_stop"}])


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
