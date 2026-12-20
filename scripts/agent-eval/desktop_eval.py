#!/usr/bin/env python3
"""Desktop agent eval: how well an agent uses a desktop through Gregale's
desktop tools, with the accessibility tree (ADR-20261124075005 amendment 9)
and with pixels only.

Each run starts a fresh desktop from the sandbox desktop image in a Docker
container (on this machine, or on a KVM-less host reached with --ssh), applies
the task's setup, gives a headless agent the two desktop tools from
cmd/desktop-eval-mcp (the management server's own handlers, over docker exec)
and nothing else, then checks the desktop's end state and records success,
turns, tool use, tokens, cost and time. The variants:

  tree    the tools as Gregale serves them: the focused window's
          accessibility tree when the agent asks for it (tree true), and
          the element action
  pixels  the same tools without the tree fields and the element action
  tree-always  every screenshot and act answer carries the tree unless the
          call says tree false (amendment 11, before amendment 13 made it
          opt-in again)
  full-size  the tree variant's tools answering every screenshot at the
          screen's size and taking screen pixels, as before amendment 16
          scaled a screen larger than 1280x800 (compare with tree at
          --resolution 1920x1080)
  one-step  the tree variant's tools without action steps: one action per
          act call, as before amendment 23 (compare with tree)
  no-text  the tree variant's tools without find_text and clicks by text,
          as before amendment 25 (compare with tree; the image needs
          tesseract-ocr for tree's text answers)
  no-choose-file  the tree variant's tools without choose_file, as before
          amendment 26: the agent works file dialogs with the mouse and
          keyboard (compare with tree on desktop_tasks_long.json)
  hosted  gregale_desktop, the stateless agents' tool, through the real
          platform: TestMetalAgentDesktopTool's bridge (--bridge) runs each
          call through apid, agentd, schedd and vmmd in a desktop VM
  run     a hosted computer-use run (ADR-20261215080439) on an API desktop
          session through the same bridge: Gregale's own model loop, not an
          agent CLI; the bridge calls Anthropic with the request outboundd
          builds (FAAS_E2E_ANTHROPIC_API_KEY on the test host) and agentd
          acts. Whether agentd groups a turn's actions (amendment 1) is the
          harness's FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS; the record's
          variant gains +steps when it does
  run-batch  run with the batch prompt (amendment 1 §3)

  python3 scripts/agent-eval/desktop_eval.py run --variants tree,pixels \\
      --ssh ubuntu@host --ssh-key key.pem --sudo --image gregale/sandbox-desktop:eval

The desktop is not a Gregale session: this measures the agent with the tools
and the guest programs, not the microVM path (agentd, schedd, vmmd).
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import re
import shlex
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import agent_eval  # noqa: E402  (shares the Claude command parsing and runner)

TASKS = HERE / "desktop_tasks.json"
REPO = HERE.parent.parent
VARIANTS = ("tree", "pixels", "tree-always", "full-size", "one-step", "no-text", "no-choose-file", "hosted", "run", "run-batch")
# The variants that need no local MCP server: the bridge serves them.
BRIDGE_VARIANTS = {"hosted", "run", "run-batch"}
# $ per million tokens (input, output, cache read) for a run's cost; cache
# writes are billed as input here, so it is a slight underestimate.
RUN_PRICES = {"claude-opus-5-5": (4.0, 20.0, 0.20), "claude-sonnet-5-5": (2.0, 10.0, 0.10), "claude-haiku-5-5": (0.10, 0.50, 0.01)}
SERVER = "desktop"
TOOLS = (f"mcp__{SERVER}__gregale_screenshot_sandbox_desktop", f"mcp__{SERVER}__gregale_act_sandbox_desktop")
HOSTED_TOOLS = (f"mcp__{SERVER}__gregale_desktop",)
DESKTOP_USER = "1000:1000"
RESOLUTION = "1280x800"
PROMPT = ("You are using a Linux desktop (Xfce) through the gregale desktop tools; its sandbox_id is {sandbox}. "
          "Work only through those tools: look at the screen, then act on it.\n\nTask: {task}\n\n"
          "When the task is done, reply with DONE and one line on what you did.")
HOSTED_PROMPT = ("You are using a Linux desktop (Xfce) through the gregale_desktop tool; the desktop is already open and its "
                 "session_id is {sandbox}. Work only through that tool: look at the screen, then act on it.\n\nTask: {task}\n\n"
                 "When the task is done, reply with DONE and one line on what you did.")
SETUP_KINDS = ("mkdir", "write", "start", "wait_http")
CHECK_KINDS = ("file", "jsonl_last", "xfconf", "paths")


class EvalError(Exception):
    pass


def load_tasks(path: Path = TASKS) -> list[dict]:
    tasks = json.loads(path.read_text())
    seen = set()
    for t in tasks:
        for key in ("id", "kind", "prompt", "setup", "checks", "budget_usd", "timeout_s"):
            if key not in t:
                raise EvalError(f"task {t.get('id', '?')} has no {key}")
        if t["id"] in seen:
            raise EvalError(f"task {t['id']} is listed twice")
        seen.add(t["id"])
        for step in t["setup"]:
            if step["kind"] not in SETUP_KINDS:
                raise EvalError(f"task {t['id']}: setup kind {step['kind']}")
            if step["kind"] == "write" and ("content" in step) == ("content_file" in step):
                raise EvalError(f"task {t['id']}: write needs content or content_file")
            if "content_file" in step:
                # Beside the task file, wherever --task-file puts it.
                step["content_file"] = str(path.parent.resolve() / step["content_file"])
        if t.get("typed_credentials") is not None and not all({"name", "value", "sites"} <= set(c) for c in t["typed_credentials"]):
            raise EvalError(f"task {t['id']}: each typed credential needs name, value and sites")
        if not t["checks"]:
            raise EvalError(f"task {t['id']} has no checks")
        for check in t["checks"]:
            if check["kind"] not in CHECK_KINDS:
                raise EvalError(f"task {t['id']}: check kind {check['kind']}")
    return tasks


class Docker:
    """docker on this machine, or on --ssh's host."""

    def __init__(self, ssh: str = "", ssh_key: str = "", sudo: bool = False):
        self.ssh, self.ssh_key, self.sudo = ssh, ssh_key, sudo

    def argv(self, args: list[str]) -> list[str]:
        docker = (["sudo", "-n"] if self.sudo else []) + ["docker", *args]
        if not self.ssh:
            return docker
        ssh = ["ssh", "-o", "BatchMode=yes", "-o", "ControlMaster=auto", "-o",
               "ControlPath=/tmp/de-%C", "-o", "ControlPersist=300"]
        if self.ssh_key:
            ssh += ["-i", self.ssh_key]
        return ssh + [self.ssh, "--", " ".join(shlex.quote(a) for a in docker)]

    def run(self, args: list[str], data: bytes | None = None, timeout: float = 120, check: bool = True) -> subprocess.CompletedProcess:
        done = subprocess.run(self.argv(args), input=data, capture_output=True, timeout=timeout)
        if check and done.returncode != 0:
            raise EvalError(f"docker {args[0]} failed ({done.returncode}): {agent_eval._text(done.stderr)[-300:]}")
        return done

    def exec(self, name: str, cmd: list[str], data: bytes | None = None, check: bool = True, timeout: float = 60) -> subprocess.CompletedProcess:
        args = ["exec"] + (["-i"] if data is not None else []) + ["-e", "DISPLAY=:0", name] + cmd
        return self.run(args, data=data, check=check, timeout=timeout)

    def write(self, name: str, path: str, content: bytes) -> None:
        self.exec(name, ["sh", "-c", 'mkdir -p "$(dirname "$1")" && cat > "$1"', "sh", path], data=content)

    def start(self, name: str, cmd: list[str]) -> None:
        self.run(["exec", "-d", name] + cmd)


class Bridge:
    """A desktop session on the real platform, through TestMetalAgentDesktopTool's bridge.

    open and close are gregale_desktop calls; exec runs task setup and checks
    in the session's VM over vmmd, outside the agent's path."""

    def __init__(self, url: str):
        self.url = url.rstrip("/")

    def _post(self, path: str, body: dict, timeout: float) -> dict:
        req = urllib.request.Request(self.url + path, data=json.dumps(body).encode(), method="POST",
                                     headers={"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=timeout) as res:
                return json.loads(res.read())
        except urllib.error.HTTPError as e:
            raise EvalError(f"bridge {path}: HTTP {e.code} {e.read()[:300]!r}") from e
        except OSError as e:
            raise EvalError(f"bridge {path}: {e}") from e

    def open(self, resolution: str = RESOLUTION) -> tuple[str, float]:
        started = time.monotonic()
        out = self._post("/call", {"action": "open", "resolution": resolution}, 480)
        result = json.loads(out.get("text") or "{}")
        if not result.get("session_id") or result.get("error"):
            raise EvalError(f"open: {out.get('text')}")
        return result["session_id"], round(time.monotonic() - started, 1)

    def close(self, session: str) -> None:
        try:
            self._post("/call", {"action": "close", "session_id": session}, 120)
        except EvalError:
            pass

    def open_api(self, resolution: str = RESOLUTION) -> tuple[str, float]:
        """An API desktop session: runs refuse agent-thread sessions."""
        out = self._post("/session", {"resolution": resolution}, 600)
        if not out.get("session_id"):
            raise EvalError(f"open session: {out}")
        return out["session_id"], round(out.get("open_s") or 0, 1)

    def close_api(self, session: str) -> None:
        try:
            self._post("/session/close", {"session_id": session}, 120)
        except EvalError:
            pass

    def run(self, session: str, goal: str, model: str, batch: bool, timeout_s: int) -> dict:
        return self._post("/run", {"session_id": session, "goal": goal, "model": model, "batch": batch, "timeout_s": timeout_s},
                          timeout_s + 300)

    def exec(self, name: str, cmd: list[str], data: bytes | None = None, check: bool = True, timeout: float = 60,
             background: bool = False) -> subprocess.CompletedProcess:
        if data is not None:
            raise EvalError("bridge exec takes no stdin")
        out = self._post("/exec", {"session_id": name, "argv": cmd, "background": background, "timeout_s": int(timeout)}, timeout + 60)
        done = subprocess.CompletedProcess(cmd, out.get("exit_code", 1), (out.get("stdout") or "").encode(), (out.get("stderr") or "").encode())
        if check and done.returncode != 0:
            raise EvalError(f"exec {cmd[0]} failed ({done.returncode}): {done.stderr[-300:]!r}")
        return done

    def write(self, name: str, path: str, content: bytes) -> None:
        self.exec(name, ["sh", "-c", 'mkdir -p "$(dirname "$1")" && printf %s "$2" | base64 -d > "$1"', "sh", path,
                         base64.b64encode(content).decode()])

    def start(self, name: str, cmd: list[str]) -> None:
        self.exec(name, cmd, background=True)


def start_desktop(docker: Docker, image: str, name: str, resolution: str = RESOLUTION) -> None:
    """A fresh desktop as the session's uid with no network, like the image smoke test."""
    docker.run(["run", "-d", "--name", name, "--network", "none", "--user", DESKTOP_USER, "-e", "HOME=/home/app",
                "--shm-size", "512m", "--entrypoint", "/usr/local/bin/gregale-desktop", image, "start", "--resolution", resolution])
    docker.exec(name, ["/usr/local/bin/gregale-desktop", "wait", "--timeout", "90"], timeout=120)


def apply_setup(docker: Docker, name: str, setup: list[dict]) -> None:
    for step in setup:
        kind = step["kind"]
        if kind == "mkdir":
            docker.exec(name, ["mkdir", "-p", step["path"]])
        elif kind == "write":
            content = step["content"].encode() if "content" in step else Path(step["content_file"]).read_bytes()
            docker.write(name, step["path"], content)
        elif kind == "start":
            docker.start(name, step["cmd"])
        elif kind == "wait_http":
            probe = "import sys,urllib.request\nurllib.request.urlopen(sys.argv[1], timeout=2)"
            for _ in range(30):
                if docker.exec(name, ["python3", "-c", probe, step["url"]], check=False).returncode == 0:
                    break
                time.sleep(1)
            else:
                raise EvalError(f"setup: {step['url']} never answered")


def _read(docker: Docker, name: str, path: str) -> str | None:
    done = docker.exec(name, ["cat", path], check=False)
    return agent_eval._text(done.stdout) if done.returncode == 0 else None


def check_file(text: str | None, check: dict) -> tuple[bool, str]:
    if text is None:
        return False, f"{check['path']} is missing"
    raw = text.rstrip("\n").split("\n")
    if check.get("line_ending") == "crlf" and not all(line.endswith("\r") for line in raw):
        return False, f"{check['path']} does not end every line with CRLF"
    lines = [line.rstrip() for line in raw]
    if lines != check["lines"]:
        return False, f"{check['path']} has {lines!r}"
    return True, f"{check['path']} matches"


def check_jsonl_last(text: str | None, check: dict) -> tuple[bool, str]:
    if not text or not text.strip():
        return False, f"nothing was submitted ({check['path']} is empty)"
    lines = text.strip().splitlines()
    if "count" in check and len(lines) != check["count"]:
        return False, f"{len(lines)} submissions, want {check['count']}: {lines[:5]!r}"
    last = json.loads(lines[-1])
    if "keys" in check:
        if sorted(last) != sorted(check["keys"]):
            return False, f"last submission has {sorted(last)!r}, want {sorted(check['keys'])!r}"
        return True, "the last submission matches"
    wrong = {k: last.get(k) for k, v in check["fields"].items() if last.get(k) != v}
    present = [k for k in check.get("absent", []) if k in last]
    if wrong or present:
        return False, f"last submission {last!r}: wrong {wrong!r}, should be absent {present!r}"
    return True, "the last submission matches"


# xfconf keeps settings in xfconfd, which writes its files late; the check asks
# it over the desktop's session bus, found in xfsettingsd's environment.
XFCONF_QUERY = ('p=$(pgrep -u "$(id -u)" -x xfsettingsd | head -1) && '
                'export "$(tr "\\0" "\\n" < /proc/$p/environ | grep ^DBUS_SESSION_BUS_ADDRESS=)" && '
                'xfconf-query -c "$1" -p "$2"')


def check_xfconf(value: str | None, check: dict) -> tuple[bool, str]:
    if value is None:
        return False, f"{check['channel']} {check['property']} is not set"
    if value.strip() != check["equals"]:
        return False, f"{check['channel']} {check['property']} = {value.strip()!r}"
    return True, f"{check['channel']} {check['property']} = {check['equals']}"


def check_paths(present: dict, check: dict) -> tuple[bool, str]:
    missing = [p for p in check.get("exist", []) if not present.get(p)]
    left = [p for p in check.get("absent", []) if present.get(p)]
    if missing or left:
        return False, f"missing {missing!r}, still there {left!r}"
    return True, "every path is where it should be"


def run_checks(docker: Docker, name: str, checks: list[dict]) -> list[dict]:
    results = []
    for check in checks:
        if check["kind"] == "paths":
            paths = check.get("exist", []) + check.get("absent", [])
            present = {p: docker.exec(name, ["test", "-e", p], check=False).returncode == 0 for p in paths}
            ok, why = check_paths(present, check)
        elif check["kind"] == "file":
            ok, why = check_file(_read(docker, name, check["path"]), check)
        elif check["kind"] == "jsonl_last":
            ok, why = check_jsonl_last(_read(docker, name, check["path"]), check)
        else:
            done = docker.exec(name, ["sh", "-c", XFCONF_QUERY, "sh", check["channel"], check["property"]], check=False)
            ok, why = check_xfconf(agent_eval._text(done.stdout) if done.returncode == 0 else None, check)
        results.append({"kind": check["kind"], "ok": ok, "detail": why})
    return results


def tool_use(metrics: dict, variant: str = "tree") -> dict:
    """The desktop tools' calls by what they asked for. In the tree-always
    variant every screenshot, and every act that answers with one, carries
    the tree unless the call says tree false: each counts as a tree read."""
    use = {"screenshots": 0, "tree_reads": 0, "actions": 0, "element_actions": 0, "pixel_actions": 0, "step_calls": 0,
           "text_finds": 0, "text_clicks": 0}
    pixel = {"click", "double_click", "triple_click", "right_click", "middle_click", "move", "drag", "mouse_down", "mouse_up"}
    default_tree = variant == "tree-always"
    names = [n for n, count in (metrics.get("tool_calls") or {}).items() for _ in range(count)]
    inputs = metrics.get("tool_inputs") or []
    for raw in inputs:
        try:
            args = json.loads(raw)
        except json.JSONDecodeError:
            continue
        if args.get("find_text"):
            use["text_finds"] += 1
        if args.get("action") in ("screenshot", "open"):
            use["screenshots"] += 1
        elif args.get("action") == "tree":
            use["tree_reads"] += 1
        elif "action" in args:
            # action steps (amendment 23): each step is an action.
            steps = (args.get("steps") or []) if args["action"] == "steps" else [args]
            use["step_calls"] += args["action"] == "steps"
            for step in steps:
                use["actions"] += 1
                if step.get("action") == "element":
                    use["element_actions"] += 1
                elif step.get("action") in pixel and step.get("text"):
                    # a click by text (amendment 25) names no pixel.
                    use["text_clicks"] += 1
                elif step.get("action") in pixel:
                    use["pixel_actions"] += 1
            if args.get("screenshot", True) and args.get("tree", default_tree):
                use["tree_reads"] += 1
        elif "sandbox_id" in args:
            use["screenshots"] += 1
            if args.get("tree", default_tree or bool(args.get("tree_scope") or args.get("tree_app"))):
                use["tree_reads"] += 1
    use["other_tools"] = sum(1 for n in names if n not in TOOLS + HOSTED_TOOLS)
    return use


def claude_command(prompt: str, run_dir: Path, mcp_binary: str, docker: Docker, sandbox: str, variant: str, budget: float, model: str | None,
                   typed: list | None = None) -> list[str]:
    if variant == "hosted":
        config = {"mcpServers": {SERVER: {"command": sys.executable, "args": [str(HERE / "desktop_bridge_mcp.py"), "--bridge", mcp_binary]}}}
        path = run_dir / "mcp.json"
        path.write_text(json.dumps(config))
        command = ["claude", "-p", prompt, "--output-format", "stream-json", "--verbose", "--no-session-persistence",
                   "--max-budget-usd", f"{budget:.2f}", "--permission-mode", "dontAsk", "--allowedTools", *HOSTED_TOOLS,
                   "--strict-mcp-config", "--mcp-config", str(path)]
        return command + (["--model", model] if model else [])
    args = ["-sandbox", sandbox]
    if variant == "pixels":
        args.append("-pixels")
    elif variant == "tree-always":
        args.append("-tree-always")
    elif variant == "full-size":
        args.append("-full-size")
    elif variant == "one-step":
        args.append("-one-step")
    elif variant == "no-text":
        args.append("-no-text")
    elif variant == "no-choose-file":
        args.append("-no-choose-file")
    if typed:
        # The task's fixture typed credentials (ADR-20261124075005 amendment
        # 27): only the eval server reads the file; the agent gets MCP tools
        # alone, so it knows the names and never the values.
        creds = run_dir / "typed-credentials.json"
        creds.touch(mode=0o600)
        creds.write_text(json.dumps(typed))
        args += ["-typed-credentials", str(creds)]
    if docker.ssh:
        args += ["-ssh", docker.ssh] + (["-ssh-key", docker.ssh_key] if docker.ssh_key else [])
    if docker.sudo:
        args.append("-sudo")
    config = {"mcpServers": {SERVER: {"command": mcp_binary, "args": args}}}
    path = run_dir / "mcp.json"
    path.write_text(json.dumps(config))
    command = ["claude", "-p", prompt, "--output-format", "stream-json", "--verbose", "--no-session-persistence",
               "--max-budget-usd", f"{budget:.2f}", "--permission-mode", "dontAsk", "--allowedTools", *TOOLS,
               "--strict-mcp-config", "--mcp-config", str(path)]
    if model:
        command += ["--model", model]
    return command


def run_cost(model: str, usage: dict) -> float | None:
    prices = RUN_PRICES.get(model)
    if not prices:
        return None
    cached = usage.get("cache_read_tokens") or 0
    fresh = max((usage.get("input_tokens") or 0) - cached, 0)
    return round((fresh * prices[0] + (usage.get("output_tokens") or 0) * prices[1] + cached * prices[2]) / 1e6, 4)


def run_one_hosted_run(task: dict, variant: str, options) -> dict:
    """One task as a hosted computer-use run through the bridge."""
    bridge = Bridge(options.bridge)
    model = options.model or "claude-sonnet-5-5"
    record = {"task": task["id"], "kind": task["kind"], "variant": variant, "agent": "run", "model": model,
              "resolution": getattr(options, "resolution", RESOLUTION)}
    started = time.monotonic()
    session = ""
    try:
        if task.get("typed_credentials"):
            raise EvalError(f"task {task['id']} uses typed credentials, which the run variants do not set up")
        session, record["open_s"] = bridge.open_api(getattr(options, "resolution", RESOLUTION))
        record["sandbox"] = session
        apply_setup(bridge, session, task["setup"])
        out = bridge.run(session, task["prompt"], model, variant == "run-batch", task["timeout_s"])
        if out.get("agentd_steps"):
            record["variant"] = variant + "+steps"
        usage = out.get("usage") or {}
        record.update({"completed": out.get("state") == "succeeded", "turns": usage.get("calls"), "steps": out.get("steps"),
                       "blocks": out.get("blocks"), "actions": out.get("actions"), "screens": out.get("screens"),
                       "input_tokens": usage.get("input_tokens"), "output_tokens": usage.get("output_tokens"),
                       "cache_read_tokens": usage.get("cache_read_tokens"), "cost_usd": run_cost(model, usage) or 0.0,
                       "agent_s": round(out.get("agent_s") or 0, 1), "model_s": round(out.get("model_s") or 0, 1),
                       "run_state": out.get("state"), "answer": (out.get("answer") or "")[-300:]})
        if out.get("error_code"):
            record["error"] = f"{out['error_code']}: {out.get('error_detail', '')[:300]}"
        record["checks"] = run_checks(bridge, session, task["checks"])
        record["success"] = all(c["ok"] for c in record["checks"])
    except (EvalError, subprocess.TimeoutExpired) as e:
        record["success"], record["error"] = False, f"harness: {e}"
    except Exception as e:  # noqa: BLE001 - one broken run must not end the whole eval
        record["success"], record["error"] = False, f"harness: {type(e).__name__}: {e}"
    finally:
        record["wall_s"] = round(time.monotonic() - started, 1)
        if session and not options.keep:
            bridge.close_api(session)
    return record


def run_summary(records: list[dict]) -> str:
    """The run variants' own table: model calls, actions and time."""
    runs = [r for r in records if r.get("agent") == "run"]
    if not runs:
        return ""
    rows = ["", "| Task | Variant | Success | Model calls | Blocks | Actions | Screens | Cost $ | Model s | Agent s |",
            "|---|---|---|---|---|---|---|---|---|---|"]
    for r in runs:
        rows.append(f"| {r['task']} | {r['variant']} | {'yes' if r.get('success') else 'no'} | {r.get('turns', '-')} | "
                    f"{r.get('blocks', '-')} | {r.get('actions', '-')} | {r.get('screens', '-')} | {r.get('cost_usd') or 0:.2f} | "
                    f"{r.get('model_s', '-')} | {r.get('agent_s', '-')} |")
    by = {}
    for r in runs:
        v = by.setdefault(r["variant"], {"n": 0, "ok": 0, "calls": 0, "actions": 0, "cost": 0.0, "secs": 0.0})
        v["n"] += 1
        v["ok"] += 1 if r.get("success") else 0
        v["calls"] += r.get("turns") or 0
        v["actions"] += r.get("actions") or 0
        v["cost"] += r.get("cost_usd") or 0
        v["secs"] += r.get("agent_s") or 0
    rows += ["", "| Variant | Success | Mean model calls | Mean actions | Mean cost $ | Mean agent s |", "|---|---|---|---|---|---|"]
    for name, v in by.items():
        n = v["n"]
        rows.append(f"| {name} | {v['ok']}/{n} | {v['calls'] / n:.1f} | {v['actions'] / n:.1f} | {v['cost'] / n:.3f} | {v['secs'] / n:.0f} |")
    return "\n".join(rows) + "\n"


def run_one(task: dict, variant: str, docker: Docker, options) -> dict:
    if variant in ("run", "run-batch"):
        return run_one_hosted_run(task, variant, options)
    hosted = variant == "hosted"
    sandbox = f"gde-{task['id']}-{variant}-{uuid.uuid4().hex[:6]}"
    run_dir = Path(tempfile.mkdtemp(prefix=f"desktop-eval-{task['id']}-{variant}-"))
    record = {"task": task["id"], "kind": task["kind"], "variant": variant, "agent": "claude", "sandbox": sandbox,
              "resolution": getattr(options, "resolution", RESOLUTION)}
    started = time.monotonic()
    backend = Bridge(options.bridge) if hosted else docker
    try:
        if hosted and task.get("typed_credentials"):
            raise EvalError(f"task {task['id']} uses typed credentials, which the hosted variant cannot hold")
        if hosted:
            sandbox, record["open_s"] = backend.open(getattr(options, "resolution", RESOLUTION))
            record["sandbox"] = sandbox
        else:
            start_desktop(docker, options.image, sandbox, getattr(options, "resolution", RESOLUTION))
        apply_setup(backend, sandbox, task["setup"])
        prompt = (HOSTED_PROMPT if hosted else PROMPT).format(sandbox=sandbox, task=task["prompt"])
        command = claude_command(prompt, run_dir, options.bridge if hosted else options.mcp_binary, docker, sandbox, variant,
                                 task["budget_usd"], options.model, task.get("typed_credentials"))
        agent_started = time.monotonic()
        lines = agent_eval.invoke(command, run_dir, dict(os.environ), task["timeout_s"], record)
        record["agent_s"] = round(time.monotonic() - agent_started, 1)
        (run_dir / "agent.jsonl").write_text("\n".join(lines))
        metrics = agent_eval.parse_claude(lines)
        record.update({k: metrics[k] for k in ("completed", "turns", "cost_usd", "input_tokens", "output_tokens",
                                                "cache_read_tokens", "cache_write_tokens", "error")})
        record["answer"] = metrics["answer"][-300:]
        record["tools"] = tool_use(metrics, variant)
        record["checks"] = run_checks(backend, sandbox, task["checks"])
        record["success"] = all(c["ok"] for c in record["checks"])
    except (EvalError, subprocess.TimeoutExpired) as e:
        record["success"], record["error"] = False, f"harness: {e}"
    except Exception as e:  # noqa: BLE001 - one broken run must not end the whole eval
        record["success"], record["error"] = False, f"harness: {type(e).__name__}: {e}"
    finally:
        record["wall_s"] = round(time.monotonic() - started, 1)
        record["log"] = str(run_dir / "agent.jsonl")
        try:
            if hosted:
                if not options.keep:
                    backend.close(sandbox)
            elif not options.keep:
                docker.run(["rm", "-f", sandbox], check=False)
        except Exception as e:  # noqa: BLE001
            record["cleanup_error"] = f"{type(e).__name__}: {e}"
    return record


def summary(records: list[dict]) -> str:
    rows = ["| Task | Variant | Success | Turns | Actions (element/pixel) | Tree reads | Text (find/click) | Screenshots | Cost $ | Agent s |",
            "|---|---|---|---|---|---|---|---|---|---|"]
    for r in records:
        t = r.get("tools") or {}
        rows.append(f"| {r['task']} | {r['variant']} | {'yes' if r.get('success') else 'no'} | {r.get('turns', '-')} | "
                    f"{t.get('actions', '-')} ({t.get('element_actions', '-')}/{t.get('pixel_actions', '-')}) | {t.get('tree_reads', '-')} | "
                    f"{t.get('text_finds', '-')}/{t.get('text_clicks', '-')} | {t.get('screenshots', '-')} | {r.get('cost_usd', 0):.2f} | {r.get('agent_s', '-')} |")
    by_variant = {}
    for r in records:
        v = by_variant.setdefault(r["variant"], {"runs": 0, "ok": 0, "cost": 0.0, "turns": 0, "secs": 0.0})
        v["runs"] += 1
        v["ok"] += 1 if r.get("success") else 0
        v["cost"] += r.get("cost_usd") or 0
        v["turns"] += r.get("turns") or 0
        v["secs"] += r.get("agent_s") or 0
    rows += ["", "| Variant | Success | Mean turns | Mean cost $ | Mean agent s |", "|---|---|---|---|---|"]
    for name, v in by_variant.items():
        n = v["runs"]
        rows.append(f"| {name} | {v['ok']}/{n} | {v['turns'] / n:.1f} | {v['cost'] / n:.2f} | {v['secs'] / n:.0f} |")
    return "\n".join(rows) + "\n"


def build_mcp(out: Path) -> str:
    binary = out / "desktop-eval-mcp"
    subprocess.run(["go", "build", "-o", str(binary), "./cmd/desktop-eval-mcp"], cwd=REPO, check=True)
    return str(binary)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    run = sub.add_parser("run", help="run tasks × variants")
    run.add_argument("--tasks", default="", help="comma-separated task ids (default: all)")
    run.add_argument("--task-file", default=str(TASKS), help="the task list (desktop_tasks_hard.json: the harder set; desktop_tasks_long.json: longer workflows; desktop_tasks_cross.json: across programs; desktop_tasks_secrets.json: signing in with typed credentials)")
    run.add_argument("--variants", default=",".join(VARIANTS))
    run.add_argument("--repeat", type=int, default=1)
    run.add_argument("--image", default="gregale/sandbox-desktop:eval")
    run.add_argument("--resolution", default=RESOLUTION, help="the desktop's screen, WIDTHxHEIGHT")
    run.add_argument("--ssh", default="", help="run docker on this ssh destination")
    run.add_argument("--ssh-key", default="")
    run.add_argument("--sudo", action="store_true", help="run docker with sudo")
    run.add_argument("--model", default=None)
    run.add_argument("--mcp-binary", default="", help="a built cmd/desktop-eval-mcp (default: go build it)")
    run.add_argument("--out", default="", help="results directory (default: a new temp directory)")
    run.add_argument("--keep", action="store_true", help="keep each run's desktop container")
    run.add_argument("--bridge", default="http://127.0.0.1:18790", help="the hosted variant's desktop bridge")
    listing = sub.add_parser("list", help="list the tasks")
    listing.add_argument("--task-file", default=str(TASKS))
    options = parser.parse_args(argv)
    tasks = load_tasks(Path(options.task_file))
    if options.command == "list":
        for t in tasks:
            print(f"{t['id']:22} {t['kind']}")
        return 0
    wanted = [x for x in options.tasks.split(",") if x]
    unknown = set(wanted) - {t["id"] for t in tasks}
    variants = [v for v in options.variants.split(",") if v]
    if unknown or not set(variants) <= set(VARIANTS):
        parser.error(f"unknown tasks {sorted(unknown)} or variants {variants}")
    selected = [t for t in tasks if not wanted or t["id"] in wanted]
    out = Path(options.out or tempfile.mkdtemp(prefix="desktop-eval-"))
    out.mkdir(parents=True, exist_ok=True)
    if set(variants) - BRIDGE_VARIANTS:
        options.mcp_binary = options.mcp_binary or build_mcp(out)
    docker = Docker(options.ssh, options.ssh_key, options.sudo)
    records = []
    for _ in range(options.repeat):
        for task in selected:
            for variant in variants:
                record = run_one(task, variant, docker, options)
                records.append(record)
                with (out / "results.jsonl").open("a") as f:
                    f.write(json.dumps(record) + "\n")
                print(f"{task['id']} {variant}: {'PASS' if record.get('success') else 'FAIL'} "
                      f"turns={record.get('turns')} cost=${record.get('cost_usd') or 0:.2f} {record.get('error') or ''}", flush=True)
    (out / "summary.md").write_text(summary(records) + run_summary(records))
    print(summary(records) + run_summary(records))
    print(f"results: {out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
