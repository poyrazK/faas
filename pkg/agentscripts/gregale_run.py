"""What a script of a Gregale agent can do (ADR-20270101112736).

A script follows the fixed steps of an agent's good run. It stops, and its run
fails with the step's name, when something is not as it was. Only ask() calls
a model.

    from gregale_run import inputs, tool, sh, ask, expect, finish

    order = tool("read-order", "shop__get_order", {"id": inputs["order"]})
    expect("total" in order, "the order has no total")
    finish({"total": order["total"]})
"""

import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

__all__ = ["inputs", "tool", "sh", "ask", "expect", "finish", "stop", "Stopped"]

_INPUT = os.environ.get("GREGALE_SCRIPT_INPUT_DIR", "/input")
_OUTPUT = os.environ.get("GREGALE_SCRIPT_OUTPUT_DIR", "/work/output")
_MARK = "gregale-script-stopped: "
_STEPS_MAX = 500
_STEP_CHARS = 80
_REASON_CHARS = 500
_ANSWER_TOKENS = 4096


class Stopped(Exception):
    """The script cannot go on. Gregale reports the step and the reason."""

    def __init__(self, reason, step=""):
        super().__init__(reason)
        self.reason, self.step = str(reason), step


_steps = set()
_last = ""


def _begin(step):
    global _last
    if not isinstance(step, str) or not step.strip() or len(step) > _STEP_CHARS or not step.isprintable():
        raise Stopped("a step needs a name of 1 to %d printable characters" % _STEP_CHARS, _last)
    if step in _steps:
        raise Stopped("the step name is used twice; put what differs in it, like an ID", step)
    if len(_steps) >= _STEPS_MAX:
        raise Stopped("a script has at most %d steps" % _STEPS_MAX, step)
    _steps.add(step)
    _last = step
    print("gregale-script: " + step, file=sys.stderr, flush=True)


def _read_inputs():
    try:
        with open(os.path.join(_INPUT, "event.json"), encoding="utf-8") as f:
            return json.load(f)
    except FileNotFoundError:
        return {}


inputs = _read_inputs()


def _seconds_left():
    try:
        return max(1.0, float(os.environ["GREGALE_RUN_DEADLINE"]) - time.time())
    except (KeyError, ValueError):
        return 3600.0


# The relay is on loopback: a proxy variable must not send a call elsewhere.
_http = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def _post(step, url, body, headers, what):
    """Sends once. A call whose answer was lost may have happened, so it is
    never sent again."""
    request = urllib.request.Request(url, json.dumps(body).encode(), {"Content-Type": "application/json", **headers})
    try:
        with _http.open(request, timeout=_seconds_left()) as response:
            return json.load(response)
    except urllib.error.HTTPError as e:
        detail = e.read(2000).decode("utf-8", "replace")
        raise Stopped("%s was refused (HTTP %d): %s" % (what, e.code, detail), step) from None
    except (OSError, ValueError) as e:
        raise Stopped("%s gave no answer and may have happened: %s" % (what, e), step) from None


def tool(step, name, args=None):
    """Calls one of the agent's tools, under its rules, limits and approvals.

    Returns the tool's answer: the value when it is JSON, else the text."""
    _begin(step)
    url = os.environ.get("GREGALE_CAPABILITY_MCP_URL")
    if not url:
        raise Stopped("the agent has no tools", step)
    answer = _post(
        step,
        url,
        {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": name, "arguments": args or {}}},
        {"Accept": "application/json, text/event-stream"},
        "the call of " + name,
    )
    if not isinstance(answer, dict):
        raise Stopped("%s gave an unreadable answer" % name, step)
    if answer.get("error"):
        raise Stopped("%s failed: %s" % (name, answer["error"].get("message", "")), step)
    result = answer.get("result") or {}
    text = "\n".join(c.get("text", "") for c in result.get("content") or [] if c.get("type") == "text")
    if result.get("isError"):
        raise Stopped("%s failed: %s" % (name, text), step)
    try:
        return json.loads(text)
    except ValueError:
        return text


def sh(step, command, cwd=None):
    """Runs a shell command in the run's machine and returns what it printed.

    Starts in the checkout when the run has one, else in the working directory.
    Quote what comes from inputs with shlex.quote()."""
    _begin(step)
    repo = os.path.join(_INPUT, "repo")
    done = subprocess.run(
        ["/bin/sh", "-c", command],
        cwd=cwd or (repo if os.path.isdir(repo) else None),
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        encoding="utf-8",
        errors="replace",
    )
    if done.stderr:
        print(done.stderr, file=sys.stderr, end="", flush=True)
    if done.returncode != 0:
        raise Stopped("the command ended with %d: %s" % (done.returncode, done.stderr[-300:].strip()), step)
    return done.stdout


def ask(step, prompt, schema, model):
    """Asks the agent's model for a JSON object of this schema: one model call,
    and one more when the first answer does not match."""
    _begin(step)
    base = prompt + "\n\nAnswer with one JSON object only, no other text. It must match this JSON Schema:\n" + json.dumps(schema)
    asked, problem = base, ""
    for _ in range(2):
        text = _complete(step, asked, model)
        try:
            value = json.loads(text[text.index("{") : text.rindex("}") + 1])
            problem = _mismatch(value, schema, "the answer")
        except ValueError:
            problem = "the answer is not a JSON object"
        if not problem:
            return value
        asked = base + "\n\nAn earlier answer was refused: " + problem
    raise Stopped("the model's answer does not fit: " + problem, step)


def _complete(step, prompt, model):
    messages = [{"role": "user", "content": prompt}]
    base = os.environ.get("ANTHROPIC_BASE_URL", "").rstrip("/")
    if base:
        if not base.endswith("/v1"):
            base += "/v1"
        answer = _post(
            step,
            base + "/messages",
            {"model": model, "max_tokens": _ANSWER_TOKENS, "messages": messages},
            {"anthropic-version": "2023-06-01", "x-api-key": os.environ.get("ANTHROPIC_API_KEY", "")},
            "the model call",
        )
        return "".join(c.get("text", "") for c in answer.get("content") or [] if c.get("type") == "text")
    base = os.environ.get("OPENAI_BASE_URL", "").rstrip("/")
    if not base:
        raise Stopped("the agent has no model", step)
    answer = _post(
        step,
        base + "/chat/completions",
        {"model": model, "max_completion_tokens": _ANSWER_TOKENS, "messages": messages},
        {"Authorization": "Bearer " + os.environ.get("OPENAI_API_KEY", "")},
        "the model call",
    )
    choices = answer.get("choices") or [{}]
    return (choices[0].get("message") or {}).get("content") or ""


_TYPES = {
    "object": dict,
    "array": list,
    "string": str,
    "boolean": bool,
    "integer": int,
    "number": (int, float),
    "null": type(None),
}


def _mismatch(value, schema, where):
    """The common part of JSON Schema: type, enum, properties, required, items.
    The run's own result is checked in full by Gregale."""
    if not isinstance(schema, dict):
        return ""
    kinds = schema.get("type", [])
    kinds = [kinds] if isinstance(kinds, str) else kinds
    if kinds and not any(
        isinstance(value, _TYPES.get(k, object)) and not (isinstance(value, bool) and k in ("integer", "number")) for k in kinds
    ):
        return "%s is not of type %s" % (where, " or ".join(kinds))
    if "enum" in schema and value not in schema["enum"]:
        return "%s is not one of the allowed values" % where
    if isinstance(value, dict):
        for name in schema.get("required", []):
            if name not in value:
                return "%s has no %s" % (where, name)
        known = schema.get("properties", {})
        for name, part in value.items():
            if name in known:
                problem = _mismatch(part, known[name], where + "." + name)
            else:
                problem = where + " has an unknown " + name if schema.get("additionalProperties") is False else ""
            if problem:
                return problem
    if isinstance(value, list):
        for i, part in enumerate(value):
            problem = _mismatch(part, schema.get("items"), "%s[%d]" % (where, i))
            if problem:
                return problem
    return ""


def expect(condition, why):
    """Stops the script when the world is not as it was in the good run."""
    if not condition:
        raise Stopped(why, _last)


def stop(why):
    """Stops the script."""
    raise Stopped(why, _last)


def finish(result):
    """Writes the run's result. The script must do this once, at its end."""
    if not isinstance(result, dict):
        raise Stopped("the result must be a JSON object", _last)
    path = os.path.join(_OUTPUT, "result.json")
    os.makedirs(_OUTPUT, exist_ok=True)
    with open(path + ".tmp", "w", encoding="utf-8") as f:
        json.dump(result, f)
    os.replace(path + ".tmp", path)


def _report(step, reason):
    """The last line of the log says why the script stopped; agentd reads it."""
    line = json.dumps({"step": step[:_STEP_CHARS], "reason": " ".join(reason.split())[:_REASON_CHARS]})
    print("\n" + _MARK + line, file=sys.stderr, flush=True)


def _main(path):
    import runpy
    import traceback

    try:
        runpy.run_path(path, run_name="__main__")
    except Stopped as e:
        _report(e.step or _last, e.reason)
        return 1
    except SystemExit as e:
        if e.code in (None, 0):
            pass
        else:
            _report(_last, "the script exited with %s" % e.code)
            return 1
    except Exception as e:
        traceback.print_exc()
        _report(_last, "%s: %s" % (type(e).__name__, e))
        return 1
    if not os.path.exists(os.path.join(_OUTPUT, "result.json")):
        _report(_last, "the script ended without finish()")
        return 1
    return 0


if __name__ == "__main__":
    # The script imports this module by name: give it this one, so that both
    # see the same steps and the same Stopped.
    sys.modules["gregale_run"] = sys.modules["__main__"]
    sys.exit(_main(sys.argv[1]))
