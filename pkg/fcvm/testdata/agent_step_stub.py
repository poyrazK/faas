"""Stand-in model server for TestMetalAgentRunRewind.

Answers the OpenAI Responses and Anthropic Messages APIs like a model that
takes STEPS steps, each writing one file with the harness's own tool, and
then finishes. A conversation that holds SECONDWORD, the rewind's new
instruction, is finished at once. Each request logs the marks and the tool
results it held.

A conversation that holds TEAMWORD instead writes main1, starts two subagents
that write three files each, and writes main2 and main3 while they work or
after them, as the harness has it. Each of its calls, and each of theirs,
logs its step number, who made it and the tool results it held.

usage: agent_step_stub.py PORT LOG STEPS
"""
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOG, STEPS = open(sys.argv[2], "a", encoding="utf-8"), int(sys.argv[3])
MARKS = ("FIRSTWORD", "SECONDWORD")


def log(line):
    LOG.write(line + "\n")
    LOG.flush()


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


def write_call(body, name, call_id):
    """The harness's own way to write /work/<name>."""
    path, text = f"/work/{name}", f"{name}\n"
    names = {t.get("name") for t in tools(body)}
    shell = f"echo {name} > {path}"
    for name, args in (("Write", {"file_path": path, "content": text}), ("write", {"filePath": path, "content": text}),
                       ("exec", f"text(await tools.exec_command({json.dumps({'cmd': shell})}))")):
        if name in names:
            return name, args, call_id, "functions"
    raise SystemExit(f"no tool to write a file with among {sorted(map(str, names))}")


def subagent_call(body, n):
    """The harness's own way to start subagent <n>."""
    names, task = {t.get("name") for t in tools(body)}, f"SUBWORD{n} write your files"
    for name, args in (("Agent", {"description": f"part {n}", "prompt": task, "subagent_type": "general-purpose"}),
                       ("task", {"description": f"part {n}", "prompt": task, "subagent_type": "general"}),
                       ("spawn_agent", {"task_name": f"part{n}", "message": task, "fork_turns": "none"})):
        if name in names:
            return name, args, f"spawn{n}", "collaboration"
    raise SystemExit(f"no tool to start a subagent with among {sorted(map(str, names))}")


def team_calls(body, raw, step):
    """The next tool calls of a TEAMWORD conversation or one of its subagents."""
    done = [call for call, _ in tool_results(body)]
    who = "main" if "TEAMWORD" in raw else "sub1" if "SUBWORD1" in raw else "sub2"
    log(f"TEAM {step} {who} {','.join(done)}")
    if who != "main":
        time.sleep(0.4 if who == "sub1" else 0.6)
        return [write_call(body, f"{who}_{len(done) + 1}", f"{who}_{len(done) + 1}")] if len(done) < 3 else []
    if "main1" not in done:
        return [write_call(body, "main1", "main1")]
    if "spawn1" not in done:
        return [subagent_call(body, 1), subagent_call(body, 2)]
    for name in ("main2", "main3"):
        if name not in done:
            return [write_call(body, name, name)]
    if "wait_agent" in {t.get("name") for t in tools(body)} and len(done) < 9:  # Codex ends without its subagents
        return [("wait_agent", {"timeout_ms": 10000}, f"wait{len(done)}", "collaboration")]
    return []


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
        step, calls = 0, []
        if tools(body):  # not a title or summary request
            results = tool_results(body)
            step = len(results) + 1
            log(f"REQUEST {','.join([m for m in MARKS if m in raw] + [call for call, _ in results])}")
            if results:
                log(f"RESULT {results[-1][0]} {json.dumps(results[-1][1])[:400]}")
            if "SECONDWORD" not in raw and ("TEAMWORD" in raw or "SUBWORD" in raw):
                calls = team_calls(body, raw, self.headers["X-Gregale-Agent-Run-Step"].split(";")[0])
            elif "SECONDWORD" not in raw and step <= STEPS:
                calls = [write_call(body, f"step{step}", f"call{step}")]
        if "responses" in self.path:
            self.answer_responses(step, calls)
        else:
            self.answer_messages(body, step, calls)

    def answer_responses(self, step, calls):
        items = [{"type": "message", "role": "assistant", "id": "m1", "status": "completed",
                "content": [{"type": "output_text", "text": "done", "annotations": []}]}]
        if calls:
            items = [{"type": "custom_tool_call" if name == "exec" else "function_call", "id": f"f{call_id}", "call_id": call_id, "namespace": space,
                      "name": name, "status": "completed", **({"input": args} if name == "exec" else {"arguments": json.dumps(args)})}
                     for name, args, call_id, space in calls]
        usage = {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2,
                 "input_tokens_details": {"cached_tokens": 0}, "output_tokens_details": {"reasoning_tokens": 0}}
        self.sse([{"type": "response.created", "response": {"id": f"r{step}"}},
                  *({"type": "response.output_item.done", "output_index": i, "item": item} for i, item in enumerate(items)),
                  {"type": "response.completed", "response": {"id": f"r{step}", "output": items, "usage": usage}}])

    def answer_messages(self, body, step, calls):
        message = {"id": f"msg_{step}", "type": "message", "role": "assistant", "model": body.get("model", "x"), "content": [],
                   "stop_reason": None, "stop_sequence": None, "usage": {"input_tokens": 1, "output_tokens": 1}}
        blocks, stop = [({"type": "text", "text": ""}, {"type": "text_delta", "text": "done"})], "end_turn"
        if calls:
            blocks = [({"type": "tool_use", "id": call_id, "name": name, "input": {}}, {"type": "input_json_delta", "partial_json": json.dumps(args)})
                      for name, args, call_id, _ in calls]
            stop = "tool_use"
        if not body.get("stream"):
            content = [{"type": "tool_use", "id": c[2], "name": c[0], "input": c[1]} for c in calls] or [{"type": "text", "text": "done"}]
            self.json({**message, "content": content, "stop_reason": stop})
            return
        self.sse([{"type": "message_start", "message": message},
                  *(e for i, (block, delta) in enumerate(blocks) for e in (
                      {"type": "content_block_start", "index": i, "content_block": block},
                      {"type": "content_block_delta", "index": i, "delta": delta},
                      {"type": "content_block_stop", "index": i})),
                  {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None}, "usage": {"output_tokens": 1}},
                  {"type": "message_stop"}])


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
