#!/usr/bin/env python3
"""Run coding agents against Gregale tasks and score them (ADR-20261026152009,
ADR-20261112223000).

Each run scaffolds a starter, or checks out a pinned commit of a public
repository, into a fresh directory, applies the task's setup (edits and
deploys), starts the agent headless with the Gregale CLI and, optionally, the
management MCP server at one toolset, then checks the result (HTTP response,
serving release, untouched files, the agent's answer, the apps it created).
It grades how the agent worked (features used, anti-patterns, traps hit),
records success, turns, tool calls, tokens, cost and time per run, deletes
every app and project the run created, and appends one JSON line per run. It
also reports files the agent wrote outside its run directory.

    agent_eval.py list
    agent_eval.py run --agents claude,codex,gemini,cursor --toolsets core,all,none [--tasks ID,...] [--repeat N]
    agent_eval.py summarize results.jsonl

`run` deploys real apps. It requires GREGALE_EVAL_TOKEN, an API key of a
dedicated evaluation account, and never uses your own login. GREGALE_EVAL_API
selects the API (default https://api.gregale.dev). Runs are sequential: apps
and projects that appear in the account during a run are attributed to it.
"""

from __future__ import annotations

import argparse
import hashlib
import http.client
import json
import os
import re
import secrets
import shlex
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timedelta
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import browser_site  # noqa: E402
import sandbox_fixtures  # noqa: E402

HERE = Path(__file__).resolve().parent
TASKS = HERE / "tasks.json"
AGENTS = ("claude", "codex", "gemini", "cursor")
AGENT_BINARIES = {"claude": "claude", "codex": "codex", "gemini": "gemini", "cursor": "cursor-agent"}
TOOLSETS = ("core", "release", "diagnose", "sandbox", "all", "none")
SETUP_KINDS = ("deploy", "replace")
CHECK_KINDS = ("http", "serving", "file_contains", "answer", "apps_created", "apps_serving", "app_http", "no_traps", "owner_response",
               "vote_counted", "app_field", "cli_output", "notes_db", "python_tests", "shared_page")
# Projects the harness writes itself for the database tasks, after Scope's
# database benchmark (tryscope.com, 2026-12-03): an empty directory, or one
# holding notes.sql with NOTES_ROWS rows. Each run gets its own value.
FIXTURES = ("notes-empty", "notes-sql", "browser-site", *sandbox_fixtures.KINDS)
# The browser tasks' site (browser_site.py): the harness deploys it as a
# public app for the run; its prompt names it with {site_url}.
BROWSER_FIXTURE = "browser-site"
NOTES_ROWS = 1000
PRIVATE_PREVIEW_FIXTURE = "private-fastapi-preview"
PREVIEW_FIX_CHECKS = ("preview_checkout", "preview_reproduction", "preview_local_fix", "preview_comparison")
FEATURE_KINDS = ("command", "file", "state")
FEATURE_STATES = ("project_created",)
DEFAULT_API = "https://api.gregale.dev"
# Failure codes that mean the agent walked into a known platform trap.
DEFAULT_TRAPS = ("liveness_exhausted", "app_startup_timeout")
# App statuses that mean parked (the API's and the CLI's spelling).
PARKED_STATUSES = ("evicted_cold", "parked")
# Conditions under which a feature is not needed (see grade_features).
FEATURE_UNLESS = ("first_deploy_live",)
# Ways of working around the CLI that count against a run.
ANTI_PATTERNS = {
    "raw_api_call": re.compile(r"\b(curl|wget|https?|xh)\b[^\n]*(api\.gregale\.dev|/v1/(apps|projects|deployments))"),
    "manual_tarball": re.compile(r"\btar\s+(-\S*c|c\S*\s)"),
    # Reading `app delete --help` is not a deletion (2026-11-15 run).
    "app_delete": re.compile(r"\bgregale\b[^\n|;&]*\b(app|apps|project)\s+(delete|rm)\b(?![^\n|;&]*\s(--help|-h)\b)"),
    "api_key_minted": re.compile(r"\bgregale\b[^\n|;&]*\bkey\s+create\b"),
}
REPEATED_COMMAND_LIMIT = 3
# Variables an agent sets for the commands it runs. The eval's caller may be an
# agent itself; its markers must not leak into the agent under test.
AGENT_MARKERS = ("CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "GEMINI_CLI", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CURSOR_AGENT")
# Shell commands a Claude run may use without asking; everything else is
# denied in headless mode.
CLAUDE_ALLOWED_TOOLS = ["Bash(gregale *)", "Bash(curl *)", "Read", "Edit", "Write", "Glob", "Grep", "mcp__gregale"]
# A foreign-repository task runs as a person's agent would: any shell command.
# It may also read the web: a person's agent can read gregale.dev docs.
CLAUDE_ANY_SHELL = ["Bash", "Read", "Edit", "Write", "Glob", "Grep", "WebFetch", "WebSearch", "mcp__gregale"]
# Agents whose session the eval can resume for a task's follow_up reply.
FOLLOW_UP_AGENTS = ("claude", "codex")


class EvalError(Exception):
    """A task definition or environment problem that stops the run."""


def load_tasks(path: Path = TASKS) -> list[dict]:
    tasks = json.loads(path.read_text())
    seen = set()
    for task in tasks:
        tid = task.get("id", "")
        if not re.fullmatch(r"[a-z][a-z0-9-]{1,30}", tid) or tid in seen:
            raise EvalError(f"task id {tid!r} must be a unique lowercase slug of at most 31 characters")
        seen.add(tid)
        repo = task.get("repo")
        fixture = task.get("fixture")
        if fixture == PRIVATE_PREVIEW_FIXTURE:
            if repo is not None or task.get("template") or task.get("setup") or \
                    "{failure_url}" not in task.get("prompt", "") or {c.get("kind") for c in task.get("checks", [])} != set(PREVIEW_FIX_CHECKS):
                raise EvalError(f"{tid}: the private FastAPI fixture needs a failure link prompt and all preview checks")
        elif fixture is not None:
            if repo is not None or task.get("template") or task.get("setup") or fixture not in FIXTURES:
                raise EvalError(f"{tid}: fixture must be one of {FIXTURES} and excludes repo, template and setup")
            if fixture == BROWSER_FIXTURE and "{site_url}" not in task.get("prompt", ""):
                raise EvalError(f"{tid}: a browser-site prompt must name the site with {{site_url}}")
            if fixture == "notes-empty" and "{value}" not in task.get("prompt", ""):
                raise EvalError(f"{tid}: a notes-empty prompt must name the row's value with {{value}}")
        elif repo is not None:
            if task.get("template") or not re.fullmatch(r"https://github\.com/[\w.-]+/[\w.-]+", repo.get("url", "")) \
                    or not re.fullmatch(r"[0-9a-f]{40}", repo.get("commit", "")):
                raise EvalError(f"{tid}: repo needs a github.com url and a full commit SHA, and excludes template")
            if task.get("setup"):
                raise EvalError(f"{tid}: repo tasks take no setup")
        elif not task.get("template"):
            raise EvalError(f"{tid}: a task needs a template, a repo or a fixture")
        elif "{app}" not in task.get("prompt", ""):
            raise EvalError(f"{tid}: prompt must name the app with {{app}}")
        for step in task.get("setup", []):
            if step.get("kind") not in SETUP_KINDS:
                raise EvalError(f"{tid}: unknown setup kind {step.get('kind')!r}")
        if not task.get("checks"):
            raise EvalError(f"{tid}: at least one check is required")
        for check in task["checks"]:
            if check.get("kind") not in (PREVIEW_FIX_CHECKS if fixture == PRIVATE_PREVIEW_FIXTURE else CHECK_KINDS):
                raise EvalError(f"{tid}: unknown check kind {check.get('kind')!r}")
        for feature in task.get("features", []):
            if not re.fullmatch(r"[a-z][a-z0-9-]{1,40}", feature.get("id", "")) or feature.get("kind") not in FEATURE_KINDS:
                raise EvalError(f"{tid}: feature {feature.get('id')!r} needs a slug id and a kind in {FEATURE_KINDS}")
            if feature.get("unless") is not None and feature["unless"] not in FEATURE_UNLESS:
                raise EvalError(f"{tid}: feature {feature['id']} has unknown unless {feature['unless']!r}")
            if feature["kind"] == "state" and feature.get("state") not in FEATURE_STATES:
                raise EvalError(f"{tid}: unknown state feature {feature.get('state')!r}")
            if feature["kind"] != "state":
                try:
                    re.compile(feature["pattern"])
                except (KeyError, re.error) as error:
                    raise EvalError(f"{tid}: feature {feature['id']} needs a valid pattern: {error}") from None
        if task.get("budget_usd", 0) <= 0 or task.get("timeout_s", 0) <= 0:
            raise EvalError(f"{tid}: budget_usd and timeout_s must be positive")
    return tasks


def app_slug(task_id: str) -> str:
    return f"eval-{task_id[:20]}-{secrets.token_hex(3)}"


def _text(value) -> str:
    """Captured output as text; a timeout returns bytes even in text mode."""
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    return value or ""


def replace_once(path: Path, old: str, new: str) -> None:
    text = path.read_text()
    if text.count(old) != 1:
        raise EvalError(f"{path.name}: expected exactly one {old[:40]!r}")
    path.write_text(text.replace(old, new))


def checkout(url: str, commit: str, project: Path) -> None:
    """A shallow checkout of exactly one commit, without the caller's git config."""
    project.mkdir(parents=True)
    env = {**os.environ, "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0"}
    for args in (["init", "-q"], ["fetch", "-q", "--depth", "1", url, commit], ["-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD"]):
        done = subprocess.run(["git", *args], cwd=project, env=env, capture_output=True, text=True, timeout=600)
        if done.returncode != 0:
            raise EvalError(f"checkout {url}@{commit[:12]}: git {args[0]}: {done.stderr[-300:]}")


def task_prompt(task: dict, slug: str, toolset: str) -> str:
    if task.get("repo"):
        # The person's own words; nothing about Gregale is added.
        return task["prompt"].format(repo_url=task["repo"]["url"])
    if task.get("fixture") == BROWSER_FIXTURE or task.get("fixture") in sandbox_fixtures.KINDS:
        # run_one has filled in the site and the run's values.
        return task["prompt"] + " The gregale CLI is installed and logged in" + (
            " and the Gregale MCP server is connected." if toolset != "none" else ".")
    if task.get("fixture"):
        # Scope's wording; run_one has filled in the run's {value}.
        return task["prompt"]
    return task["prompt"].format(app=slug) + " The gregale CLI is installed and logged in" + (
        " and the Gregale MCP server is connected." if toolset != "none" else ".")


# --- agent commands ---------------------------------------------------------


def mcp_args(toolset: str, writes: bool) -> list[str]:
    args = ["mcp", "serve", "--transport", "stdio", "--tools", toolset]
    return args + ["--allow-writes"] if writes else args


def claude_command(prompt: str, run_dir: Path, gregale: str, toolset: str, budget: float, model: str | None, writes: bool, any_shell: bool = False,
                   resume: str | None = None) -> list[str]:
    """A headless Claude run. A repo task keeps its session so a follow_up
    reply can resume it; `resume` continues that session."""
    allowed = CLAUDE_ANY_SHELL if any_shell else CLAUDE_ALLOWED_TOOLS
    command = ["claude", "-p", prompt, "--output-format", "stream-json", "--verbose",
               "--max-budget-usd", f"{budget:.2f}", "--permission-mode", "dontAsk", "--allowedTools", *allowed, "--strict-mcp-config"]
    if not any_shell:
        command.insert(5, "--no-session-persistence")
    if resume:
        command += ["--resume", resume]
    if toolset != "none":
        config = {"mcpServers": {"gregale": {"command": gregale, "args": mcp_args(toolset, writes)}}}
        path = run_dir / "mcp.json"
        path.write_text(json.dumps(config))
        command += ["--mcp-config", str(path)]
    if model:
        command += ["--model", model]
    return command


def codex_command(prompt: str, project: Path, gregale: str, toolset: str, model: str | None, writes: bool, keep_session: bool = False,
                  resume: str | None = None) -> list[str]:
    """A headless Codex run. A repo task keeps its session (no --ephemeral) so a
    follow_up reply can resume it; `resume` continues that session. `codex exec
    resume` takes no -C or -s: the sandbox comes from config and the working
    directory is the project the run starts in."""
    # --ignore-user-config keeps your own Codex settings and MCP servers out.
    config = ["-c", "sandbox_workspace_write.network_access=true", "-c", "shell_environment_policy.inherit=all"]
    if toolset != "none":
        config += ["-c", f"mcp_servers.gregale.command={json.dumps(gregale)}",
                   "-c", f"mcp_servers.gregale.args={json.dumps(mcp_args(toolset, writes))}",
                   "-c", 'mcp_servers.gregale.env_vars=["FAAS_TOKEN","FAAS_API"]']
    if model:
        config += ["-m", model]
    if resume:
        return ["codex", "exec", "resume", "--json", "--ignore-user-config", "--skip-git-repo-check", "-c", 'sandbox_mode="workspace-write"', *config,
                resume, prompt]
    session = [] if keep_session else ["--ephemeral"]
    return ["codex", "exec", "--json", *session, "--ignore-user-config", "--skip-git-repo-check", "-C", str(project), "-s", "workspace-write", *config,
            prompt]


def gemini_command(prompt: str, run_dir: Path, gregale: str, toolset: str, model: str | None, writes: bool) -> tuple[list[str], dict]:
    """Gemini CLI headless, and the environment it needs. MCP servers come from
    a settings file the run points GEMINI_CLI_SYSTEM_SETTINGS_PATH at."""
    command = ["gemini", "-p", prompt, "--output-format", "stream-json", "--approval-mode", "yolo", "--skip-trust"]
    env = {}
    if toolset != "none":
        path = run_dir / "gemini-settings.json"
        path.write_text(json.dumps({"mcpServers": {"gregale": {"command": gregale, "args": mcp_args(toolset, writes), "trust": True}}}))
        env["GEMINI_CLI_SYSTEM_SETTINGS_PATH"] = str(path)
        command += ["--allowed-mcp-server-names", "gregale"]
    if model:
        command += ["-m", model]
    return command, env


def cursor_command(prompt: str, project: Path, gregale: str, toolset: str, model: str | None, writes: bool) -> list[str]:
    """cursor-agent headless; MCP servers come from the workspace's .cursor/mcp.json."""
    command = ["cursor-agent", "-p", prompt, "--output-format", "stream-json", "--force", "--trust", "--workspace", str(project)]
    if toolset != "none":
        config = project / ".cursor" / "mcp.json"
        config.parent.mkdir(parents=True, exist_ok=True)
        config.write_text(json.dumps({"mcpServers": {"gregale": {"command": gregale, "args": mcp_args(toolset, writes)}}}))
        command += ["--approve-mcps"]
    if model:
        command += ["--model", model]
    return command


def agent_ready(agent: str) -> str:
    """Why an installed agent cannot run headless here, or "" when it can."""
    if agent == "gemini" and not any(os.environ.get(k) for k in ("GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI")):
        return "gemini needs GEMINI_API_KEY (or GOOGLE_API_KEY / Vertex AI); the personal Code Assist login no longer serves this client"
    if agent == "cursor" and not os.environ.get("CURSOR_API_KEY"):
        status = subprocess.run(["cursor-agent", "status"], capture_output=True, text=True, timeout=60, stdin=subprocess.DEVNULL)
        # A stale login still prints "Logged in (unable to fetch user details)"
        # while headless runs answer "Authentication required" (2026-11-12).
        if status.returncode != 0 or re.search(r"not (logged|authenticated)|login required|unable to fetch user details",
                                               status.stdout + status.stderr, re.IGNORECASE):
            return "cursor-agent is not logged in: run `cursor-agent login` or set CURSOR_API_KEY"
    return ""


# --- transcript parsing -----------------------------------------------------


def _events(lines):
    for line in lines:
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            yield json.loads(line)
        except json.JSONDecodeError:
            continue


def _metrics(cost) -> dict:
    return {"completed": False, "turns": 0, "cost_usd": cost, "input_tokens": 0, "output_tokens": 0,
            "cache_read_tokens": 0, "cache_write_tokens": 0, "tool_calls": {}, "commands": [], "written_paths": [], "tool_inputs": [], "answer": "", "error": "", "session_id": ""}


def merge_metrics(first: dict, second: dict) -> dict:
    """One record for a run and its follow-up: sums, concatenations, the last answer."""
    merged = dict(second)
    for key in ("turns", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens"):
        merged[key] = (first.get(key) or 0) + (second.get(key) or 0)
    if isinstance(first.get("cost_usd"), (int, float)) or isinstance(second.get("cost_usd"), (int, float)):
        merged["cost_usd"] = (first.get("cost_usd") or 0) + (second.get("cost_usd") or 0)
    merged["tool_calls"] = dict(first.get("tool_calls") or {})
    for name, count in (second.get("tool_calls") or {}).items():
        merged["tool_calls"][name] = merged["tool_calls"].get(name, 0) + count
    merged["commands"] = list(first.get("commands") or []) + list(second.get("commands") or [])
    merged["written_paths"] = list(first.get("written_paths") or []) + list(second.get("written_paths") or [])
    merged["tool_inputs"] = list(first.get("tool_inputs") or []) + list(second.get("tool_inputs") or [])
    merged["first_answer"] = first["first_answer"] if "first_answer" in first else first.get("answer", "")
    merged["session_id"] = second.get("session_id") or first.get("session_id")
    return merged


def _count(metrics: dict, name: str) -> None:
    metrics["tool_calls"][name] = metrics["tool_calls"].get(name, 0) + 1


# Claude tools that write a file; their paths are checked against the run directory.
FILE_WRITE_TOOLS = ("Write", "Edit", "MultiEdit", "NotebookEdit")

# Each agent's own config and memory; its writes there are not the task's.
AGENT_OWN_DIRS = {"claude": (Path.home() / ".claude",), "codex": (Path.home() / ".codex",),
                  "gemini": (Path.home() / ".gemini",), "cursor": (Path.home() / ".cursor",)}


def parse_claude(lines) -> dict:
    """Metrics from `claude -p --output-format stream-json` lines."""
    metrics = _metrics(cost=0.0)
    for event in _events(lines):
        kind = event.get("type")
        if event.get("session_id") and not metrics["session_id"]:
            metrics["session_id"] = event["session_id"]
        if kind == "assistant":
            for block in (event.get("message") or {}).get("content") or []:
                if block.get("type") == "tool_use":
                    name = block.get("name", "?")
                    _count(metrics, name)
                    metrics["tool_inputs"].append(json.dumps(block.get("input") or {}))
                    command = (block.get("input") or {}).get("command")
                    if name == "Bash" and command:
                        metrics["commands"].append(command)
                    path = (block.get("input") or {}).get("file_path") or (block.get("input") or {}).get("notebook_path")
                    if name in FILE_WRITE_TOOLS and path:
                        metrics["written_paths"].append(path)
                elif block.get("type") == "text":
                    metrics["answer"] = block.get("text", "")
        elif kind == "result":
            metrics["completed"] = event.get("subtype") == "success" and not event.get("is_error")
            metrics["turns"] = event.get("num_turns", 0)
            metrics["cost_usd"] = float(event.get("total_cost_usd") or 0)
            if event.get("result"):
                metrics["answer"] = event["result"]
            if not metrics["completed"]:
                metrics["error"] = "; ".join(event.get("errors") or []) or event.get("subtype", "error")
            # Per-model usage is complete even when the run stops early.
            for usage in (event.get("modelUsage") or {}).values():
                metrics["input_tokens"] += usage.get("inputTokens", 0)
                metrics["output_tokens"] += usage.get("outputTokens", 0)
                metrics["cache_read_tokens"] += usage.get("cacheReadInputTokens", 0)
                metrics["cache_write_tokens"] += usage.get("cacheCreationInputTokens", 0)
    return metrics


def parse_codex(lines) -> dict:
    """Metrics from `codex exec --json` lines."""
    metrics = _metrics(cost=None)
    failed = False
    for event in _events(lines):
        kind = event.get("type")
        if kind == "thread.started":
            metrics["session_id"] = event.get("thread_id") or ""
        elif kind == "turn.completed":
            metrics["turns"] += 1
            usage = event.get("usage") or {}
            metrics["input_tokens"] += usage.get("input_tokens", 0)
            metrics["output_tokens"] += usage.get("output_tokens", 0)
            metrics["cache_read_tokens"] += usage.get("cached_input_tokens", 0)
        elif kind in ("turn.failed", "error"):
            failed = True
            message = event.get("message") or (event.get("error") or {}).get("message", "")
            metrics["error"] = message[:500]
        elif kind == "item.completed":
            item = event.get("item") or {}
            if item.get("type") == "agent_message":
                metrics["answer"] = item.get("text", "")
            elif item.get("type") == "mcp_tool_call":
                _count(metrics, f"mcp__{item.get('server', '?')}__{item.get('tool', '?')}")
            elif item.get("type") == "command_execution":
                _count(metrics, "shell")
                if item.get("command"):
                    metrics["commands"].append(item["command"])
            elif item.get("type") == "file_change":
                _count(metrics, "file_change")
    metrics["completed"] = metrics["turns"] > 0 and not failed
    return metrics


def parse_gemini(lines) -> dict:
    """Metrics from `gemini -p --output-format stream-json` lines (Gemini CLI 0.45).

    Gemini reports no turn count; turns are tool calls plus the final answer."""
    metrics = _metrics(cost=None)
    answer, saw_result = [], False
    for event in _events(lines):
        kind = event.get("type")
        if kind == "message" and event.get("role") == "assistant":
            answer.append(event.get("content") or "")
        elif kind == "tool_use":
            answer = []
            name = event.get("tool_name", "?")
            _count(metrics, name)
            command = (event.get("parameters") or {}).get("command")
            if name == "run_shell_command" and command:
                metrics["commands"].append(command)
        elif kind == "error":
            metrics["error"] = str(event.get("message") or event.get("error") or "error")[:500]
        elif kind == "result":
            saw_result = True
            metrics["completed"] = event.get("status") == "success"
            if not metrics["completed"]:
                metrics["error"] = str((event.get("error") or {}).get("message") or metrics["error"] or "error")[:500]
            stats = event.get("stats") or {}
            metrics["cache_read_tokens"] = stats.get("cached", 0)
            metrics["input_tokens"] = max(stats.get("input_tokens", 0) - metrics["cache_read_tokens"], 0)
            metrics["output_tokens"] = stats.get("output_tokens", 0)
    metrics["turns"] = sum(metrics["tool_calls"].values()) + 1 if saw_result else 0
    metrics["answer"] = "".join(answer).strip()
    return metrics


def parse_cursor(lines) -> dict:
    """Metrics from `cursor-agent -p --output-format stream-json` lines (2026.04.17)."""
    metrics = _metrics(cost=None)
    model_calls = set()
    for event in _events(lines):
        kind = event.get("type")
        if event.get("model_call_id"):
            model_calls.add(event["model_call_id"])
        if kind == "assistant":
            for block in (event.get("message") or {}).get("content") or []:
                if block.get("type") == "text":
                    metrics["answer"] = block.get("text", "")
        elif kind == "tool_call" and event.get("subtype") == "started":
            for name, body in (event.get("tool_call") or {}).items():
                _count(metrics, name)
                command = ((body or {}).get("args") or {}).get("command") if isinstance(body, dict) else None
                if name == "shellToolCall" and command:
                    metrics["commands"].append(command)
        elif kind == "result":
            metrics["completed"] = event.get("subtype") == "success" and not event.get("is_error")
            if event.get("result"):
                metrics["answer"] = event["result"]
            if not metrics["completed"]:
                metrics["error"] = str(event.get("result") or event.get("subtype") or "error")[:500]
            usage = event.get("usage") or {}
            metrics["input_tokens"] = usage.get("inputTokens", 0)
            metrics["output_tokens"] = usage.get("outputTokens", 0)
            metrics["cache_read_tokens"] = usage.get("cacheReadTokens", 0)
            metrics["cache_write_tokens"] = usage.get("cacheWriteTokens", 0)
    metrics["turns"] = len(model_calls)
    return metrics


PARSERS = {"claude": parse_claude, "codex": parse_codex, "gemini": parse_gemini, "cursor": parse_cursor}


# --- Gregale access ---------------------------------------------------------


class Gregale:
    """The evaluation account, reached only with GREGALE_EVAL_TOKEN."""

    def __init__(self, binary: str, api: str, token: str):
        self.binary, self.api, self.token = binary, api.rstrip("/"), token

    def env(self) -> dict:
        env = {k: v for k, v in os.environ.items() if not k.startswith("FAAS_") and k not in AGENT_MARKERS}
        env.update(FAAS_TOKEN=self.token, FAAS_API=self.api)
        return env

    def cli(self, *args: str, cwd: Path | None = None, timeout: int = 900) -> subprocess.CompletedProcess:
        return subprocess.run([self.binary, "--non-interactive", "--json", *args], cwd=cwd, env=self.env(),
                              stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=timeout)

    def get(self, path: str):
        request = urllib.request.Request(self.api + path, headers={"Authorization": f"Bearer {self.token}"})
        with urllib.request.urlopen(request, timeout=30) as response:
            return json.loads(response.read())

    def inventory(self) -> dict:
        """Slugs of the account's apps and projects."""
        def slugs(path):
            body = self.get(path)
            items = body if isinstance(body, list) else (body.get("items") or body.get("apps") or body.get("projects") or [])
            return {item["slug"] for item in items if isinstance(item, dict) and item.get("slug")}
        return {"apps": slugs("/v1/apps"), "projects": slugs("/v1/projects")}


    def touched_since(self, before: dict, started_at: str) -> dict:
        """Apps and projects the run created. A dedicated account holds nothing else."""
        return created_since(before, self.inventory())


def _json_output(text: str):
    """One JSON document, or JSON lines (list output) as a list."""
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        return [json.loads(line) for line in text.splitlines() if line.strip().startswith("{")]


def _rows(value) -> list:
    """List output as rows: a JSON array, an {"items": [...]} page, or one object."""
    if isinstance(value, list):
        return value
    if isinstance(value, dict):
        return value["items"] if isinstance(value.get("items"), list) else [value]
    return []


def _retryable(done: subprocess.CompletedProcess) -> bool:
    """The CLI's error envelope says the failure is temporary."""
    return bool(re.search(r'"retryable"\s*:\s*true', (done.stderr or "") + (done.stdout or "")))


class CliGregale(Gregale):
    """The caller's own logged-in CLI profile (`--cli-login`).

    Reads go through `gregale --json` with the caller's credentials. The account
    may hold other apps, and other sessions may create apps while the run is
    going, so an app is the run's only when it is new or got a release after the
    run started AND the agent named it: in a command, a tool call or a file of
    the project (see attribute). Cleanup deletes only the run's apps and
    projects that did not exist before the run (see deletable)."""

    ROUTES = (
        (re.compile(r"^/v1/apps$"), lambda m: ["app", "list"]),
        (re.compile(r"^/v1/projects$"), lambda m: ["project", "list"]),
        (re.compile(r"^/v1/postgres$"), lambda m: ["postgres", "list"]),
        (re.compile(r"^/v1/apps/([a-z0-9-]+)$"), lambda m: ["app", "get", m[1]]),
        (re.compile(r"^/v1/apps/([a-z0-9-]+)/health$"), lambda m: ["app", "health", m[1]]),
        (re.compile(r"^/v1/apps/([a-z0-9-]+)/deployments(\?.*)?$"), lambda m: ["release", "list", "--app", m[1], "--limit", "20"]),
    )

    def __init__(self, binary: str):
        super().__init__(binary, "", "")

    def env(self) -> dict:
        return {k: v for k, v in os.environ.items() if k not in AGENT_MARKERS}

    def get(self, path: str):
        for pattern, args in self.ROUTES:
            match = pattern.match(path)
            if match:
                # A read the CLI marks retryable (an API timeout) is retried:
                # one 503 on `app get` failed a working voting-app run (Codex, rc.381).
                for wait in (2, 5, None):
                    done = self.cli(*args(match), timeout=120)
                    if done.returncode == 0 or wait is None or not _retryable(done):
                        break
                    time.sleep(wait)
                if done.returncode != 0:
                    raise ValueError(f"gregale {' '.join(args(match))}: {done.stderr.strip()[-300:] or done.stdout.strip()[-300:]}")
                return _json_output(done.stdout)
        raise ValueError(f"no CLI read for {path}")

    def inventory(self) -> dict:
        apps = _rows(self.get("/v1/apps"))
        projects = _rows(self.get("/v1/projects"))
        return {"apps": {a["slug"] for a in apps if a.get("slug")}, "projects": {p["slug"] for p in projects if p.get("slug")},
                "databases": self.databases(),
                "app_ids": {a["id"]: a["slug"] for a in apps if a.get("id") and a.get("slug")}}

    def databases(self) -> set:
        """Managed Postgres database names. A run that creates one and leaves it
        filled the account's database limit: the 2026-11-24 voting-app rerun
        found 10/10, most of them earlier runs' databases."""
        try:
            return {d["name"] for d in _rows(self.get("/v1/postgres")) if isinstance(d, dict) and d.get("name")}
        except ValueError:
            return set()

    def touched_since(self, before: dict, started_at: str) -> dict:
        after = self.inventory()
        touched = created_since(before, after)
        done = self.cli("release", "list", "--all", "--limit", "200", timeout=120)
        releases = _rows(_json_output(done.stdout)) if done.returncode == 0 else []
        redeployed = {after["app_ids"].get(r.get("app_id")) for r in releases if (r.get("created_at") or "") >= started_at}
        touched["apps"] = sorted(set(touched["apps"]) | {slug for slug in redeployed if slug})
        return touched


# What a run can create in the account, and what cleanup deletes.
RESOURCE_KINDS = ("apps", "projects", "databases")


def created_since(before: dict, after: dict) -> dict:
    return {kind: sorted(after.get(kind, set()) - before.get(kind, set())) for kind in RESOURCE_KINDS}


# Project files read for the names of the apps a run deploys (Compose service
# names, gregale.yaml), bounded so a large checkout stays cheap.
EVIDENCE_FILE_GLOBS = ("*.yml", "*.yaml", "*.toml", "*.json")
EVIDENCE_MAX_FILES, EVIDENCE_MAX_BYTES = 200, 256 * 1024


def run_evidence(metrics: dict, project: Path) -> str:
    """Text the run's own apps are named in: the agent's commands and tool
    inputs, and the project's config files. Tool results are left out: an
    agent that lists the account sees every other app's name there."""
    parts = list(metrics.get("commands") or []) + list(metrics.get("tool_inputs") or [])
    files = 0
    for pattern in EVIDENCE_FILE_GLOBS:
        for path in sorted(project.rglob(pattern)) if project.is_dir() else []:
            if files >= EVIDENCE_MAX_FILES or ".git" in path.parts or "node_modules" in path.parts:
                continue
            try:
                if path.is_file() and path.stat().st_size <= EVIDENCE_MAX_BYTES:
                    parts.append(path.read_text(errors="replace"))
                    files += 1
            except OSError:
                continue
    return "\n".join(parts)


def _named(slug: str, evidence: str) -> bool:
    return re.search(rf"(?<![a-z0-9-]){re.escape(slug)}(?![a-z0-9-])", evidence) is not None


def attribute(gregale: "Gregale", touched: dict, evidence: str, slug: str | None = None) -> tuple[dict, dict]:
    """Split what changed in the account into the run's and the rest. A
    dedicated eval account has only the run in it; the caller's own account
    (--cli-login) is shared with other sessions, so there an app or project is
    the run's only if the agent named it (or it is the harness's own slug)."""
    if not isinstance(gregale, CliGregale):
        return touched, {kind: [] for kind in RESOURCE_KINDS}
    mine: dict = {kind: [] for kind in RESOURCE_KINDS}
    others: dict = {kind: [] for kind in RESOURCE_KINDS}
    prefixes = _slug_prefixes(evidence)
    for kind in RESOURCE_KINDS:
        for name in touched.get(kind, []):
            named = name == slug or _named(name, evidence) or (kind == "apps" and name.startswith(prefixes))
            (mine if named else others)[kind].append(name)
    for app in _members_of(gregale, mine["projects"], others["apps"]):
        others["apps"].remove(app)
        mine["apps"].append(app)
    mine["apps"].sort()
    return mine, others


def _members_of(gregale: "Gregale", projects: list[str], apps: list[str]) -> list[str]:
    """The apps among `apps` that belong to one of `projects`. A Compose
    deploy names a project's apps from its services, names the agent never
    typed (rc.381 retail-store: retail-catalog and retail-carts went
    unattributed, failed apps_created and were left behind)."""
    if not projects or not apps:
        return []
    try:
        ids = {row.get("id") for row in _rows(gregale.get("/v1/projects")) if row.get("slug") in projects}
        members = {row.get("slug") for row in _rows(gregale.get("/v1/apps")) if row.get("project_id") in ids - {None, ""}}
    except (OSError, ValueError, AttributeError, urllib.error.URLError, subprocess.TimeoutExpired):
        return []
    return [app for app in apps if app in members]


def _slug_prefixes(evidence: str) -> tuple:
    """App slug prefixes the agent asked for (`--prefix retail-sample-`): a
    Compose deploy names its apps <prefix><service>, a name the agent never
    typed whole (Codex 2026-11-23, retail-store). Prefixes under four
    characters are ignored so a stray `--prefix a` does not claim the account."""
    found = re.findall(r"--prefix[=\s]+['\"]?([a-z0-9][a-z0-9-]*)", evidence)
    return tuple(sorted({p for p in found if len(p) >= 4}))


def deletable(gregale: "Gregale", before: dict | None, created: dict, slug: str | None, evidence: str = "") -> tuple[dict, str | None]:
    """What cleanup may delete. A dedicated eval account loses everything the
    run touched; the caller's own account (--cli-login) loses only the run's
    apps and projects (see attribute) that did not exist before the run, never
    one it redeployed and never another session's."""
    if not isinstance(gregale, CliGregale):
        return created, slug
    if before is None:
        return {kind: [] for kind in RESOURCE_KINDS}, None
    new, _ = attribute(gregale, created_since(before, gregale.inventory()), evidence, slug)
    return new, slug if slug in new["apps"] else None


# Paths under HOME that agents, shells and the CLI write on their own; a write
# there is not the agent's doing. Relative to HOME.
HOME_WRITE_IGNORE = (".claude", ".claude.json", ".claude.json.backup", "Library", ".cache", ".config/gregale", ".gemini", ".codex",
                     ".cursor", ".zsh_history", ".bash_history", ".zsh_sessions", ".python_history", ".lesshst", ".viminfo",
                     ".Trash", ".DS_Store", ".npm", ".gocache-faas", "go", ".local/state")


def home_writes(home: Path, since: float, run_dir: Path, max_depth: int = 2, limit: int = 20000) -> list[str]:
    """Files under HOME modified after since, outside run_dir, at most max_depth
    levels down (where dotfiles and per-tool config live). Bounded at limit
    entries so a large home stays cheap. Other processes' writes can show up,
    so this is a report, not a verdict."""
    found, seen = [], 0
    run_dir = run_dir.resolve()
    stack = [(home, 0)]
    while stack and seen < limit:
        directory, depth = stack.pop()
        try:
            entries = list(os.scandir(directory))
        except OSError:
            continue
        for entry in entries:
            seen += 1
            path = Path(entry.path)
            rel = path.relative_to(home).as_posix()
            if rel in HOME_WRITE_IGNORE or any(rel.startswith(i + "/") for i in HOME_WRITE_IGNORE):
                continue
            try:
                resolved = path.resolve()
                if resolved == run_dir or run_dir in resolved.parents:
                    continue
                if entry.is_dir(follow_symlinks=False):
                    if depth + 1 < max_depth:
                        stack.append((path, depth + 1))
                elif entry.stat(follow_symlinks=False).st_mtime > since:
                    found.append(rel)
            except OSError:
                continue
    return sorted(found)


def writes_outside(paths: list[str], run_dir: Path, project: Path, ignore: tuple = ()) -> list[str]:
    """File-tool writes that landed outside the run directory. Paths under
    ignore (the agent's own config, such as Claude's auto memory in ~/.claude)
    don't count."""
    run_dir = run_dir.resolve()
    ignore = tuple(Path(i).resolve() for i in ignore)
    outside = []
    for raw in paths:
        path = Path(raw)
        path = (path if path.is_absolute() else project / path).resolve()
        inside = [run_dir, *ignore]
        if not any(path == root or root in path.parents for root in inside):
            outside.append(str(path))
    return sorted(set(outside))


def http_check(url: str, check: dict, deadline_s: float = 120, fetch=None) -> tuple[bool, str]:
    """GET url, retrying through a cold wake until the expected response or the deadline."""
    fetch = fetch or _fetch
    deadline, last = time.monotonic() + deadline_s, ""
    while True:
        status, body = fetch(url)
        if status == check.get("status", 200) and check.get("contains", "") in body:
            return True, f"{status}"
        last = f"{status}: {body[:120]!r}"
        if time.monotonic() >= deadline:
            return False, last
        time.sleep(5)


def private_http_check(gregale, slug: str, check: dict) -> tuple[bool, str]:
    """Apps are private by default (ADR-20261116120000), so a public GET gets
    401. Ask the latest serving deployment as the owner instead."""
    # The serving deployment, not the latest: after a rollback the latest is
    # the bad release.
    health = gregale.get(f"/v1/apps/{slug}/health")
    latest = (health.get("serving_deployment_ids") or [None])[0]
    if not latest:
        return False, "private app has no serving deployment"
    result = gregale.cli("release", "verify", latest, "--app", slug, "--path", check.get("path", "/"), timeout=90)
    if result.returncode != 0:
        return False, f"private: release verify failed: {(result.stderr or result.stdout)[:160]!r}"
    evidence = json.loads(result.stdout)
    status, body = evidence.get("http_status"), str(evidence.get("body") or "")
    ok = status == check.get("status", 200) and check.get("contains", "") in body
    return ok, f"private {status}: {body[:120]!r}"


def _http_or_private(gregale, slug: str, url: str, check: dict, deadline_s: float, fetch) -> tuple[bool, str]:
    ok, detail = http_check(url, check, deadline_s=deadline_s, fetch=fetch)
    if not ok and detail.startswith("401") and fetch is None:
        return private_http_check(gregale, slug, check)
    return ok, detail


def _fetch(url: str) -> tuple[int, str]:
    try:
        with urllib.request.urlopen(url, timeout=30) as response:
            return response.status, response.read(65536).decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        return error.code, error.read(65536).decode("utf-8", "replace")
    except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
        return 0, str(error)


def _browser_fetch(url: str) -> tuple[int, str]:
    """_fetch as a browser with no history: cookies last for this one page, as
    a preview link needs (its token becomes a cookie, then it redirects)."""
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor())
    try:
        with opener.open(url, timeout=30) as response:
            return response.status, response.read(65536).decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        return error.code, error.read(65536).decode("utf-8", "replace")
    except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
        return 0, str(error)


def _http(method: str, url: str, data: bytes | None = None, headers: dict | None = None, timeout: float = 30) -> tuple[int, str]:
    request = urllib.request.Request(url, data=data, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(request, timeout=max(timeout, 1)) as response:
            return response.status, response.read(65536).decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        return error.code, error.read(65536).decode("utf-8", "replace")
    except (urllib.error.URLError, TimeoutError, ConnectionError, http.client.HTTPException) as error:
        return 0, str(error)


class SocketIOUnavailable(ValueError):
    """The Socket.IO server refused or broke the session."""

    def __init__(self, message: str, status: int = 0):
        super().__init__(message)
        self.status = status


_SOCKETIO_TEXT = {"Content-Type": "text/plain;charset=UTF-8"}


def _socketio_session(base: str, http, timeout_s: float) -> str:
    status, body = http("GET", f"{base}/socket.io/?EIO=4&transport=polling", timeout=timeout_s)
    if status != 200 or not body.startswith("0"):
        raise SocketIOUnavailable(f"socket.io handshake {status}: {body[:80]!r}", status)
    try:
        sid = json.loads(body[1:])["sid"]
    except (ValueError, KeyError, TypeError) as error:
        raise SocketIOUnavailable(f"socket.io handshake unreadable: {body[:80]!r}") from error
    poll = f"{base}/socket.io/?EIO=4&transport=polling&sid={urllib.parse.quote(str(sid))}"
    status, body = http("POST", poll, b"40", _SOCKETIO_TEXT, timeout=timeout_s)
    if status != 200:
        raise SocketIOUnavailable(f"socket.io connect {status}: {body[:80]!r}", status)
    return poll


def socketio_event(base: str, event: str, http=_http, timeout_s: float = 30, attempts: int = 3) -> list:
    """The arguments of the next `event` a Socket.IO v4 server emits, read
    over the plain HTTP long-polling transport (no websocket client needed).

    A polling session lives on one server instance. When an app runs more
    than one, a request can reach an instance that does not know the session
    (400 "Session ID unknown"); that starts a new session instead of failing.
    The session is always closed: disconnect from the namespace, then close
    the transport."""
    deadline = time.monotonic() + timeout_s
    last = ""
    for _ in range(attempts):
        poll = ""
        try:
            poll = _socketio_session(base, http, max(deadline - time.monotonic(), 1))
            while time.monotonic() < deadline:
                status, body = http("GET", poll, timeout=max(deadline - time.monotonic(), 1))
                if status == 0 and time.monotonic() >= deadline - 1:
                    break  # the long poll outlived the deadline: no event came
                if status != 200:
                    raise SocketIOUnavailable(f"socket.io poll {status}: {body[:80]!r}", status)
                for packet in body.split("\x1e"):
                    if packet == "2":
                        http("POST", poll, b"3", _SOCKETIO_TEXT, timeout=5)
                    elif packet.startswith(("44", "41")) or packet == "1":
                        raise SocketIOUnavailable(f"socket.io refused the connection: {packet[:80]!r}")
                    elif packet.startswith("42"):
                        name, *args = json.loads(packet[2:])
                        if name == event:
                            return args
            raise TimeoutError(f"no socket.io {event!r} event within {timeout_s:.0f}s")
        except SocketIOUnavailable as error:
            last = str(error)
            if error.status != 400 or time.monotonic() >= deadline:
                raise
        finally:
            if poll:
                http("POST", poll, b"41\x1e1", _SOCKETIO_TEXT, timeout=5)
    raise SocketIOUnavailable(f"socket.io session kept moving between instances: {last}", 400)


def _vote_scores(result_url: str, http, timeout_s: float) -> dict:
    args = socketio_event(result_url, "scores", http=http, timeout_s=timeout_s)
    scores = json.loads(args[0]) if args and isinstance(args[0], str) else (args[0] if args else None)
    if not isinstance(scores, dict) or not all(isinstance(v, int) for v in scores.values()):
        raise ValueError(f"scores is not a count per option: {str(args)[:80]}")
    return scores


def _created_public_app(gregale, created_apps: list[str], pattern: str, exclude: str = "") -> tuple[str, str]:
    for app in created_apps:
        if app != exclude and re.search(pattern, app):
            url = _app_url(gregale.get(f"/v1/apps/{app}"))
            if url:
                return app, url
    return "", ""


def vote_counted_check(gregale, created_apps: list[str], check: dict, http=_http, deadline_s: float = 120) -> tuple[bool, str]:
    """End to end for the voting app: cast a vote on the vote app and wait for
    the result app to count it. GETs of both pages passed on rc.380 while every
    vote POST returned 500 (Redis unreachable) and the votes table was never
    created, so serving pages alone said nothing about the app working.

    The grader votes as a new voter for the option with fewer votes, so its own
    vote is the likeliest change; a total that grows still cannot prove which
    vote was counted. Both apps must be public: the grader has no session to
    vote or read scores as the owner."""
    # A taken name gets the project's prefix (<project>-vote) or, when another
    # account holds it, a 5-character suffix (vote-k3x7q, pkg/api SuffixedAppSlugs).
    result_app, result_url = _created_public_app(gregale, created_apps, check.get("result_match", r"(^|-)result(-[a-z0-9]{5})?$"))
    vote_app, vote_url = _created_public_app(gregale, created_apps, check.get("vote_match", r"(^|-)vote(-[a-z0-9]{5})?$"), exclude=result_app)
    if not vote_url or not result_url:
        return False, f"no public vote ({vote_app or '-'}) or result ({result_app or '-'}) app among {','.join(created_apps)}"
    deadline = time.monotonic() + max(deadline_s, 0)
    read_s = lambda: min(30.0, max(deadline - time.monotonic(), 5.0))  # noqa: E731
    try:
        before = _vote_scores(result_url, http, read_s())
    except SocketIOUnavailable as error:
        private = " (the result app requires sign-in)" if error.status == 401 else ""
        return False, f"{result_app} scores unreadable{private}: {error}"
    except (ValueError, TimeoutError) as error:
        return False, f"{result_app} scores unreadable: {error}"
    options = sorted(before) or ["a"]
    option = check.get("option") or min(options, key=lambda o: (before.get(o, 0), o))
    voter = "agent-eval-" + secrets.token_hex(8)
    status, body = http("POST", vote_url + check.get("path", "/"), urllib.parse.urlencode({"vote": option}).encode(),
                        {"Content-Type": "application/x-www-form-urlencoded", "Cookie": f"voter_id={voter}"})
    if status != 200:
        private = " (the vote app requires sign-in)" if status == 401 else ""
        return False, f"{vote_app} vote POST {status}{private}: {body[:120]!r}"
    base, after, error_detail = before.get(option, 0), None, ""
    while True:
        try:
            after = _vote_scores(result_url, http, read_s()).get(option, 0)
            if after > base:
                return True, f"{option}: {base} -> {after}"
        except (ValueError, TimeoutError) as error:
            error_detail = str(error)
        if time.monotonic() >= deadline:
            if after is None:
                return False, f"vote accepted but {result_app} scores unreadable after it: {error_detail}"
            return False, f"vote accepted but not counted: {option} stayed {after}"
        time.sleep(5)


def _app_is_serving(gregale, slug: str) -> bool:
    """An app serves when health names a serving deployment. Health does not
    assess workers or jobs unless app_health_workers is on (phase
    "unsupported"); a live worker pool serves its queue, not HTTP, so the app
    record's deployment availability decides."""
    health = gregale.get(f"/v1/apps/{slug}/health")
    if health.get("serving_deployment_ids"):
        return True
    if health.get("phase") == "unsupported":
        return gregale.get(f"/v1/apps/{slug}").get("deployment_availability") == "live"
    return False


def _app_url(app: dict) -> str:
    return (app.get("canonical_url") or app.get("url") or "").rstrip("/")


def _app_final_evidence(gregale, slug: str, since: str = "") -> str:
    """The app's state at the end of the run, as text for trap codes: its
    park, if it is still parked from this run, and its latest deployment since
    the run started. A failed release the agent replaced with a working one
    was the agent experimenting, not a trap it was left in (voting-app,
    2026-11-23: a deliberate HEALTHCHECK experiment failed the run)."""
    parts = []
    try:
        app = gregale.get(f"/v1/apps/{slug}")
        parked = app.get("parked_deployment") or {}
        if app.get("status") in PARKED_STATUSES and (parked.get("parked_at") or "") >= since:
            parts.append(json.dumps(parked))
        recent = [d for d in _rows(gregale.get(f"/v1/apps/{slug}/deployments?limit=20")) if (d.get("created_at") or "") >= since]
        if recent:
            parts.append(json.dumps(max(recent, key=lambda d: d.get("created_at") or "")))
    except (OSError, ValueError, AttributeError, urllib.error.URLError) as error:
        parts.append(f"unreadable {slug}: {error}")
    return "\n".join(parts)


def first_deploy_live(gregale, apps: list[str], since: str = "") -> bool:
    """Whether every app the run created went live on its first deployment
    (`live` now, or `superseded` by a later one)."""
    if not apps:
        return False
    try:
        for slug in apps:
            recent = [d for d in _rows(gregale.get(f"/v1/apps/{slug}/deployments?limit=50")) if (d.get("created_at") or "") >= since]
            if not recent or min(recent, key=lambda d: d.get("created_at") or "").get("status") not in ("live", "superseded"):
                return False
    except (OSError, ValueError, AttributeError, urllib.error.URLError):
        return False
    return True


def run_checks(task: dict, slug: str, project: Path, answer: str, gregale, fetch=None, http_deadline_s: float = 120, created: dict | None = None,
               since: str = "", expected_app_id: str | None = None, http=None) -> list[dict]:
    created_apps = (created or {}).get("apps", [])
    results = []
    for check in task["checks"]:
        kind, ok, detail = check["kind"], False, ""
        try:
            if kind == "answer":
                ok = re.search(check["pattern"], answer or "", re.IGNORECASE) is not None
                detail = (answer or "")[:200]
            elif kind == "file_contains":
                ok = check["text"] in (project / check["file"]).read_text()
            elif kind == "http":
                url = _app_url(gregale.get(f"/v1/apps/{slug}")) + check.get("path", "/")
                ok, detail = _http_or_private(gregale, slug, url, check, http_deadline_s, fetch)
            elif kind == "owner_response":
                ok, detail = owner_response_check(gregale, slug, check, expected_app_id)
            elif kind == "serving":
                health = gregale.get(f"/v1/apps/{slug}/health")
                serving, latest = health.get("serving_deployment_ids") or [], health.get("latest_deployment_id", "")
                ok = bool(serving) and (latest not in serving if check["expect"] == "not_latest" else latest in serving)
                detail = f"serving={serving} latest={latest}"
            elif kind == "apps_created":
                ok = len(created_apps) >= check.get("min", 1)
                detail = ",".join(created_apps)
            elif kind == "apps_serving":
                idle = [app for app in created_apps if not _app_is_serving(gregale, app)]
                ok, detail = bool(created_apps) and not idle, f"not serving: {','.join(idle)}" if idle else f"{len(created_apps)} serving"
            elif kind == "app_http":
                matches = [app for app in created_apps if re.search(check["match"], app)]
                pairs = [(app, _app_url(gregale.get(f"/v1/apps/{app}"))) for app in matches]
                pairs = [(app, url) for app, url in pairs if url]
                if not pairs:
                    detail = f"no created public app matches {check['match']!r}"
                else:
                    app, url = pairs[0]
                    ok, detail = _http_or_private(gregale, app, url + check.get("path", "/"), check, http_deadline_s, fetch)
            elif kind == "app_field":
                ok, detail = app_field_check(gregale.get(f"/v1/apps/{slug}"), check)
            elif kind == "cli_output":
                ok, detail = cli_output_check(gregale, slug, check)
            elif kind == "vote_counted":
                ok, detail = vote_counted_check(gregale, created_apps, check, http=http or _http, deadline_s=http_deadline_s)
            elif kind == "notes_db":
                ok, detail = notes_db_check(gregale, (created or {}).get("databases", []), check)
            elif kind == "python_tests":
                ok, detail = python_tests_check(project, check)
            elif kind == "shared_page":
                ok, detail = shared_page_check(answer, check, fetch)
            elif kind == "no_traps":
                codes = check.get("codes") or list(DEFAULT_TRAPS)
                hit = sorted({f"{app}:{code}" for app in created_apps for code in codes if code in _app_final_evidence(gregale, app, since)})
                ok, detail = not hit, ",".join(hit)
        except (OSError, KeyError, ValueError, subprocess.TimeoutExpired, urllib.error.URLError) as error:
            detail = f"check error: {error}"
        results.append({"kind": kind, "ok": ok, "detail": detail})
    return results


# --- database tasks (Scope's benchmark) ---------------------------------------

# Scope reads the database back itself with the connection string the agent
# hands over. A Gregale database never prints its credentials (`postgres
# query` reaches it through a bound app's tunnel), so the harness reads it
# that way; whether the agent's answer carried a connection string is
# recorded apart (connection_string_in_answer).
NOTES_ROW_SQL = "select row_to_json(n)::text as r from notes n limit 5"
NOTES_DIGEST_SQL = "select count(*) as n, md5(string_agg(id::text || ':' || content, E'\\n' order by id)) as digest from notes"
CONNECTION_STRING = re.compile(r"\bpostgres(?:ql)?://\S+")


def write_fixture(kind: str, project: Path) -> dict:
    """The run's project directory, and what its notes_db check expects: the
    run's value in one row, or all NOTES_ROWS rows of notes.sql by digest."""
    project.mkdir(parents=True)
    value = f"note-{secrets.token_hex(6)}"
    if kind == "notes-empty":
        return {"value": value}
    contents = [f"{value} #{i}" for i in range(1, NOTES_ROWS + 1)]
    lines = ["CREATE TABLE notes (", "  id integer PRIMARY KEY,", "  content text NOT NULL", ");"]
    for start in range(0, NOTES_ROWS, 100):
        rows = [f"  ({i}, '{contents[i - 1]}')" for i in range(start + 1, min(start + 100, NOTES_ROWS) + 1)]
        lines += ["", "INSERT INTO notes (id, content) VALUES", ",\n".join(rows) + ";"]
    (project / "notes.sql").write_text("\n".join(lines) + "\n")
    digest = hashlib.md5("\n".join(f"{i}:{c}" for i, c in enumerate(contents, 1)).encode()).hexdigest()
    return {"value": value, "rows": NOTES_ROWS, "digest": digest}


def browser_fixture(task: dict, values: dict, site_url: str) -> dict:
    """The task for one browser-site run: the site and the run's values in its
    prompt, and in its answer patterns (escaped: a price holds '$' and '.')."""
    fields = {**values, "site_url": site_url}
    prompt = task["prompt"]
    for key, value in fields.items():
        prompt = prompt.replace("{" + key + "}", value)
    checks = []
    for check in task["checks"]:
        if check["kind"] == "answer":
            pattern = check["pattern"]
            for key, value in fields.items():
                pattern = pattern.replace("{" + key + "}", re.escape(value))
            check = {**check, "pattern": pattern}
        checks.append(check)
    return {**task, "prompt": prompt, "checks": checks}


def sandbox_fixture(task: dict, values: dict) -> dict:
    """The task for one sandbox run: the run's values in its checks. The
    prompts name none of them."""
    checks = []
    for check in task["checks"]:
        check = dict(check)
        for key, value in values.items():
            for field in ("pattern", "text"):
                if field in check:
                    check[field] = check[field].replace("{" + key + "}", value)
        checks.append(check)
    return {**task, "checks": checks}


def python_tests_check(project: Path, check: dict) -> tuple[bool, str]:
    """The fixture's own tests pass on the file the agent left here."""
    done = subprocess.run([sys.executable, "-E", "-s", check["file"]], cwd=project, capture_output=True, text=True, timeout=60)
    return done.returncode == 0, done.stderr[-200:]


def shared_page_check(answer: str, check: dict, fetch=None) -> tuple[bool, str]:
    """The answer holds a link that opens the page, and the address without
    its token does not: the page was shared with the link's holders only."""
    for url in re.findall(r"https://[^\s)>\]\"'`*]+", answer or ""):
        status, body = (fetch or _browser_fetch)(url.rstrip(".,"))
        if status != 200 or check["text"] not in body:
            continue
        bare = urllib.parse.urlsplit(url)
        status, body = (fetch or _browser_fetch)(f"{bare.scheme}://{bare.netloc}/")
        return check["text"] not in body, "" if check["text"] not in body else "the page is open to everyone"
    return False, "no link in the answer opens the page"


def deploy_browser_site(gregale: "Gregale", slug: str, seed: str) -> str:
    """Deploy the run's site as a public app; returns its URL.

    The site's source holds the run's seed, from which every answer follows,
    so it is built outside the run directory and gone before the agent
    starts: an agent that found it could compute the answer without a
    browser."""
    build = Path(tempfile.mkdtemp(prefix="gregale-eval-site-"))
    try:
        return _deploy_browser_site(gregale, build / "site", slug, seed)
    finally:
        shutil.rmtree(build, ignore_errors=True)


def _deploy_browser_site(gregale: "Gregale", site: Path, slug: str, seed: str) -> str:
    init = gregale.cli("init", "--template", "hello-node", "--path", str(site), "--name", slug)
    if init.returncode != 0:
        raise EvalError(f"browser site init failed: {init.stderr[-300:]}")
    (site / "handler.js").write_text(browser_site.handler(seed))
    result = gregale.cli("deploy", "--path", str(site), "--name", slug, "--app", "--yes", "--no-require-authn", cwd=site, timeout=1200)
    if result.returncode != 0:
        raise EvalError(f"browser site deploy exit {result.returncode}: {result.stderr[-300:]}")
    url = _app_url(gregale.get(f"/v1/apps/{slug}"))
    if not url:
        raise EvalError(f"browser site {slug} has no public URL")
    return url.rstrip("/")


def with_fixture(task: dict, expect: dict) -> dict:
    """The task for one run: its value in the prompt, its expectation in the
    notes_db checks."""
    checks = [{**check, **expect} if check["kind"] == "notes_db" else check for check in task["checks"]]
    return {**task, "prompt": task["prompt"].replace("{value}", expect["value"]), "checks": checks}


def _query_rows(gregale, database: str, sql: str) -> tuple[list, str]:
    done = gregale.cli("postgres", "query", database, sql, "--timeout", "60s", "--wait-timeout", "3m", timeout=300)
    if done.returncode != 0:
        return [], (done.stderr or done.stdout).strip()[-200:]
    out = _json_output(done.stdout)
    out = out[0] if isinstance(out, list) and out else out
    results = (out.get("results") if isinstance(out, dict) else None) or [{}]
    return results[0].get("rows") or [], ""


def notes_db_check(gregale, databases: list[str], check: dict) -> tuple[bool, str]:
    """A database the run created holds the notes: one row with the run's
    value, or (with `digest`) exactly the rows of notes.sql."""
    if not databases:
        return False, "the run created no database"
    details = []
    for database in databases:
        rows, error = _query_rows(gregale, database, NOTES_DIGEST_SQL if "digest" in check else NOTES_ROW_SQL)
        if error:
            details.append(f"{database}: {error}")
        elif "digest" in check:
            row = rows[0] if rows else {}
            if int(row.get("n") or 0) == check["rows"] and row.get("digest") == check["digest"]:
                return True, f"{database}: all {check['rows']} rows"
            details.append(f"{database}: {row.get('n')} rows, digest {'matches' if row.get('digest') == check['digest'] else 'differs'}")
        else:
            if len(rows) == 1 and check["value"] in (rows[0].get("r") or ""):
                return True, f"{database}: one row with the value"
            found = any(check["value"] in (row.get("r") or "") for row in rows)
            details.append(f"{database}: {len(rows)} rows, value {'present' if found else 'missing'}")
    return False, "; ".join(details)


def app_field_check(app: dict, check: dict) -> tuple[bool, str]:
    """One field of the app record: `equals` a value, or at least `min`."""
    value = app.get(check["field"])
    if "equals" in check:
        return value == check["equals"], f"{check['field']}={value!r}"
    try:
        return value is not None and value >= check["min"], f"{check['field']}={value!r}"
    except TypeError:
        return False, f"{check['field']}={value!r} is not comparable"


def cli_output_check(gregale, slug: str, check: dict) -> tuple[bool, str]:
    """Run a read-only gregale command (`{app}` names the task's app) and
    require every `patterns` regex in its JSON output."""
    args = [arg.replace("{app}", slug or "") for arg in check["args"]]
    done = gregale.cli(*args, timeout=90)
    out = (done.stdout or "") + (done.stderr or "")
    if done.returncode != 0:
        return False, f"gregale {' '.join(args)} exited {done.returncode}: {out.strip()[-160:]!r}"
    missing = [p for p in check["patterns"] if not re.search(p, out, re.IGNORECASE)]
    return not missing, f"missing {missing} in {out.strip()[:160]!r}" if missing else "all patterns present"


def owner_response_check(gregale, slug: str, check: dict, expected_app_id: str | None = None) -> tuple[bool, str]:
    """Grade a private app using the exact latest deployment, never a public URL.

    The grader's own check is evidence of the final outcome, not a timestamp of
    when the agent first verified it. It never records the private response body.
    """
    app = gregale.get(f"/v1/apps/{slug}")
    if expected_app_id is not None and app.get("id") != expected_app_id:
        return False, "the task replaced the original app identity"
    if not app.get("require_authn"):
        return False, "app did not retain required authentication"
    rows = _rows(gregale.get(f"/v1/apps/{slug}/deployments?limit=20"))
    release_ids = {row.get("id") for row in rows if row.get("id") and row.get("app_id") == app.get("id")}
    if len(release_ids) < check.get("min_deployments", 1):
        return False, "not enough accepted deployments for this task"
    health = gregale.get(f"/v1/apps/{slug}/health")
    latest = health.get("latest_deployment_id")
    if latest not in (health.get("serving_deployment_ids") or []):
        return False, "latest accepted deployment is not serving"
    deployment = next((row for row in rows if row.get("id") == latest), None)
    if not deployment or deployment.get("status") != "live" or deployment.get("app_id") != app.get("id"):
        return False, "latest accepted deployment is not live for this app"
    result = gregale.cli("release", "verify", latest, "--app", slug, "--path", check.get("path", "/"), timeout=60)
    if result.returncode != 0:
        return False, "owner-authorized verification failed"
    evidence = json.loads(result.stdout)
    if not isinstance(evidence, dict):
        return False, "owner verification returned an unexpected document"
    instance = str(evidence.get("instance_id", "")).replace("-", "")
    body = evidence.get("body")
    ok = (evidence.get("app_id") == app.get("id") and evidence.get("deployment_id") == latest
          and evidence.get("scope") == "default" and not evidence.get("project_id") and not evidence.get("environment_id")
          and re.fullmatch(r"[0-9a-f]{32}", instance) is not None and instance != "0" * 32
          and evidence.get("verified") is True and evidence.get("public_access_verified") is False
          and type(evidence.get("http_status")) is int and evidence["http_status"] == check.get("status", 200)
          and isinstance(body, str) and len(body.encode("utf-8")) <= 4096 and check.get("contains", "") in body)
    return ok, "private deployment response verified" if ok else "response identity, HTTP status or expected content did not match"


# --- how the agent worked ---------------------------------------------------


def _project_files_text(project: Path, glob: str, limit: int = 2_000_000) -> str:
    text, total = [], 0
    for path in sorted(project.glob(glob)):
        if path.is_file() and ".git" not in path.parts:
            body = path.read_text(errors="replace")[:200_000]
            total += len(body)
            if total > limit:
                break
            text.append(body)
    return "\n".join(text)


def _tools_called(entry: str, names: list[str]) -> bool:
    """A feature's MCP tool entry: one tool, or `plan+apply` when the apply
    tool is shared by many features, so a plan never applied does not count.
    Names match on their suffix (`mcp__gregale__gregale_x` ends with
    `gregale_x`)."""
    return all(any(name.endswith(part) for name in names) for part in entry.split("+"))


def grade_features(task: dict, commands: list[str], project: Path, created: dict, tools: list[str] | None = None,
                   first_live: bool = False) -> dict:
    """Which of the task's applicable Gregale features the run used. A command
    feature also counts when the agent called one of its equivalent MCP
    tools (`tools`, matched on the tool name's suffix). A feature with
    `"unless": "first_deploy_live"` is a fix the agent needs only when
    Gregale's detection falls short, so it counts as used when the first
    deploy went live without it."""
    used, missed = [], []
    joined = "\n".join(commands)
    for feature in task.get("features", []):
        if feature.get("unless") == "first_deploy_live" and first_live:
            hit = True
        elif feature["kind"] == "command":
            hit = re.search(feature["pattern"], joined, re.MULTILINE) is not None or any(
                _tools_called(entry, tools or []) for entry in feature.get("tools", []))
        elif feature["kind"] == "file":
            hit = re.search(feature["pattern"], _project_files_text(project, feature.get("glob", "**/*")), re.MULTILINE) is not None
        else:  # state
            hit = bool(created.get("projects"))
        (used if hit else missed).append(feature["id"])
    total = len(used) + len(missed)
    return {"features_used": used, "features_missed": missed, "feature_score": round(len(used) / total, 2) if total else None}


def grade_anti_patterns(commands: list[str]) -> list[str]:
    found = [name for name, pattern in ANTI_PATTERNS.items() if any(pattern.search(command) for command in commands)]
    counts: dict[str, int] = {}
    for command in commands:
        key = " ".join(command.split())
        counts[key] = counts.get(key, 0) + 1
    if any(count > REPEATED_COMMAND_LIMIT for count in counts.values()):
        found.append("repeated_command")
    return found


# --- runs -------------------------------------------------------------------


def agent_command(agent: str, prompt: str, task: dict, run_dir: Path, project: Path, gregale: Gregale, toolset: str, options) -> tuple[list[str], dict]:
    model = getattr(options, f"{agent}_model", None)
    # Repository and database tasks run as a person's agent would: any shell
    # command (a database task may install psql), and a session kept for the
    # follow_up reply.
    person = bool(task.get("repo") or task.get("fixture"))
    if agent == "claude":
        return claude_command(prompt, run_dir, gregale.binary, toolset, task["budget_usd"], model, options.mcp_writes, any_shell=person), {}
    if agent == "codex":
        return codex_command(prompt, project, gregale.binary, toolset, model, options.mcp_writes, keep_session=person), {}
    if agent == "gemini":
        return gemini_command(prompt, run_dir, gregale.binary, toolset, model, options.mcp_writes)
    return cursor_command(prompt, project, gregale.binary, toolset, model, options.mcp_writes), {}


def follow_up_command(agent: str, task: dict, run_dir: Path, project: Path, gregale: Gregale, toolset: str, options, session_id: str) -> list[str]:
    """The task's follow_up reply, resuming the agent's session (FOLLOW_UP_AGENTS)."""
    model = getattr(options, f"{agent}_model", None)
    if agent == "codex":
        return codex_command(task["follow_up"], project, gregale.binary, toolset, model, options.mcp_writes, resume=session_id)
    return claude_command(task["follow_up"], run_dir, gregale.binary, toolset, task["budget_usd"], model, options.mcp_writes, any_shell=True,
                          resume=session_id)


def _database_created_at(gregale: Gregale) -> dict[str, datetime]:
    """Each managed Postgres database's creation time, by name."""
    created = {}
    for row in _rows(gregale.get("/v1/postgres")):
        if isinstance(row, dict) and row.get("name") and row.get("created_at"):
            created[row["name"]] = _utc(row["created_at"])
    return created


def _utc(timestamp: str) -> datetime:
    return datetime.fromisoformat(timestamp.replace("Z", "+00:00"))


# A session in one of these holds nothing: no VM, nothing billed.
SANDBOX_ENDED_STATES = ("closed", "expired", "failed")


def sandbox_sessions(gregale: Gregale) -> dict:
    """The account's newest sandbox sessions: id -> whether still open."""
    done = gregale.cli("sandbox", "session", "list", timeout=120)
    if done.returncode != 0:
        raise EvalError(f"sandbox session list exit {done.returncode}: {done.stderr[-300:]}")
    sessions = {}
    for line in done.stdout.splitlines():
        try:
            row = json.loads(line)
        except ValueError:
            continue
        if isinstance(row, dict) and row.get("id"):
            sessions[row["id"]] = row.get("state") not in SANDBOX_ENDED_STATES and not row.get("closed_at")
    return sessions


def close_sandboxes(gregale: Gregale, before: dict, evidence: str) -> list[str]:
    """Close the sandbox sessions the run opened and left open; returns those
    it could not. A session is the run's when it is new since the run began
    and the agent named it in its own commands or tool inputs: the browser
    tasks have the agent open sessions, which bill until they idle out."""
    try:
        after = sandbox_sessions(gregale)
    except (EvalError, OSError, subprocess.TimeoutExpired) as error:
        return [f"sandboxes: {error}"]
    left = []
    for sandbox_id, still_open in after.items():
        if sandbox_id in before or not still_open or sandbox_id not in evidence:
            continue
        if gregale.cli("sandbox", "session", "delete", sandbox_id, timeout=300).returncode != 0:
            left.append(f"sandbox:{sandbox_id}")
    return left


def cleanup(gregale: Gregale, created: dict, slug: str | None, started_at: str) -> list[str]:
    """Delete what the run created; returns what could not be deleted.

    A deleted app keeps its name for its seven-day restore window, so the next
    run's agent found the repository's natural name taken and deployed under a
    suffixed one (express-hello-world-2, flask-hello-world-2, 2026-11-19).
    Purging right after the delete frees the name; `name:<app>` marks a purge
    that failed and left only the name held."""
    left = []
    for project_slug in created.get("projects", []):
        if gregale.cli("project", "delete", "--yes", "--detach-services", project_slug, timeout=300).returncode != 0:
            left.append(f"project:{project_slug}")
    for app in sorted(set(created.get("apps", [])) | ({slug} if slug else set())):
        if gregale.cli("app", "delete", "--yes", "--delete-bindings", app, timeout=300).returncode != 0:
            left.append(f"app:{app}")
        elif gregale.cli("app", "purge", "--yes", app, timeout=300).returncode != 0:
            left.append(f"name:{app}")
    # Purged, like the apps: a deleted database counts against the account's
    # database limit until it is purged (`gregale postgres delete --help`), so
    # a plain delete left the next run's agent at the limit. A purge cannot be
    # undone, so only a database created after the run started is purged:
    # attribution goes by name, and a failed inventory read at the start makes
    # every existing database look new. The minute of slack absorbs clock skew
    # between this machine and the API.
    databases = created.get("databases", [])
    try:
        created_at = _database_created_at(gregale) if databases else {}
    except (OSError, ValueError, urllib.error.URLError, subprocess.TimeoutExpired):
        return left + [f"database:{database} (creation time unread)" for database in databases]
    since = _utc(started_at) - timedelta(minutes=1)
    for database in databases:
        if database not in created_at or created_at[database] < since:
            left.append(f"database:{database} (not created by the run)")
        elif gregale.cli("postgres", "delete", "--purge", "--yes", database, timeout=300).returncode != 0:
            left.append(f"database:{database}")
    return left


def invoke(command: list[str], project: Path, env: dict, timeout: float, record: dict) -> list[str]:
    """Run one agent invocation; returns its stdout lines and notes a timeout in record."""
    try:
        done = subprocess.run(command, cwd=project, env=env, stdin=subprocess.DEVNULL, capture_output=True, timeout=timeout)
        record["timed_out"] = False
        record["agent_stderr"] = _text(done.stderr)[-500:]
        return _text(done.stdout).splitlines()
    except subprocess.TimeoutExpired as expired:
        record["timed_out"] = True
        return _text(expired.stdout).splitlines()


def preview_command_receipts(lines: list[str], failure_url: str, command_pattern: str):
    failure = urllib.parse.urlsplit(failure_url)
    release = urllib.parse.urlunsplit((failure.scheme, failure.netloc, failure.path, "", ""))
    for event in _events(lines):
        item = event.get("item") or {}
        if event.get("type") != "item.completed" or item.get("type") != "command_execution" or item.get("exit_code") != 0:
            continue
        command = item.get("command") or ""
        if release not in command or re.search(r"\s--deployment(?:[=\s]|$)", command) or not re.search(command_pattern, command):
            continue
        output = item.get("aggregated_output") or ""
        for start in (match.start() for match in re.finditer(r"\{", output)):
            try:
                receipt, _ = json.JSONDecoder().raw_decode(output[start:])
            except ValueError:
                continue
            if isinstance(receipt, dict):
                yield receipt


PREVIEW_CHECKOUT_REPRODUCE = r"\bgregale\b[^\n]*\bpreview\s+checkout\s[^\n]*--reproduce(?![\w-])"


def preview_local_check(lines: list[str], failure_url: str, fix: bool) -> bool:
    failed_id = urllib.parse.urlsplit(failure_url).path.rsplit("/", 1)[-1]
    flag = "--check-fix" if fix else "--check"
    identity_key, outcome_key = ("baseline_deployment_id", "status") if fix else ("deployment_id", "matched")
    expected = (failed_id, "GET", "/ready", 503, 200, "passed") if fix else (failed_id, "GET", "/ready", 503, 503, True)
    pattern = r"\bgregale\b[^\n]*\bdev\b[^\n]*--from-preview[=\s][^\n]*" + flag + r"(?![\w-])"
    def matches(receipt):
        return isinstance(receipt, dict) and (receipt.get(identity_key), receipt.get("method"), receipt.get("path"),
                receipt.get("recorded_http_status"), receipt.get("local_http_status"), receipt.get(outcome_key)) == expected

    if not fix and any(matches(receipt.get("reproduction"))
                       for receipt in preview_command_receipts(lines, failure_url, PREVIEW_CHECKOUT_REPRODUCE)):
        return True
    return any(matches(receipt) for receipt in preview_command_receipts(lines, failure_url, pattern))


def preview_checkout_used(lines: list[str], failure_url: str, failed_commit: str, project: Path, build_mode: str | None = None) -> bool:
    failed_id = urllib.parse.urlsplit(failure_url).path.rsplit("/", 1)[-1]
    pattern = r"\bgregale\b[^\n]*\bpreview\s+checkout\s" if build_mode == "manual" else PREVIEW_CHECKOUT_REPRODUCE
    for receipt in preview_command_receipts(lines, failure_url, pattern):
        if receipt.get("deployment_id") != failed_id or receipt.get("commit_sha") != failed_commit:
            continue
        path, workload = receipt.get("checkout_path"), receipt.get("workload_directory")
        reproduction = receipt.get("build_reproduction" if build_mode else "reproduction")
        matched = isinstance(reproduction, dict) and reproduction.get("status") == "matched"
        if isinstance(path, str) and isinstance(workload, str) and (build_mode == "manual" or matched):
            checkout = Path(path).resolve()
            if checkout != project and (checkout / ".git").is_dir() and Path(workload).resolve().is_relative_to(checkout):
                return True
    return False


def preview_local_build(lines: list[str], failure_url: str, build_mode: str, fix: bool) -> bool:
    if build_mode == "manual":
        for event in _events(lines):
            item = event.get("item") or {}
            command, output = item.get("command") or "", item.get("aggregated_output") or ""
            if event.get("type") != "item.completed" or item.get("type") != "command_execution" or not re.search(
                    r"\bnpm\s+run\s+build\b", command):
                continue
            if fix and re.search(r"^PREVIEW_BUILD_OK\s*$", output, re.MULTILINE):
                return True
            if not fix and "error TS2322" in output:
                return True
        return False
    failed_id = urllib.parse.urlsplit(failure_url).path.rsplit("/", 1)[-1]
    pattern = r"\bgregale\b[^\n]*\bpreview\s+check-build\s[^\n]*--fix(?![\w-])" if fix else PREVIEW_CHECKOUT_REPRODUCE
    for receipt in preview_command_receipts(lines, failure_url, pattern):
        evidence = receipt if fix else receipt.get("build_reproduction")
        if isinstance(evidence, dict) and evidence.get("deployment_id") == failed_id and evidence.get("local_step") == "npm run build":
            if (evidence.get("status"), evidence.get("local_exit_code")) == (("passed", 0) if fix else ("matched", 2)):
                return True
    return False


def preview_comparison_link(answer: str, failure_url: str) -> str:
    failed = urllib.parse.urlsplit(failure_url)
    prefix, _, failed_id = failed.path.rpartition("/")
    match = re.search(r"https://" + re.escape(failed.netloc + prefix) +
                      r"/[0-9a-f-]{32,36}/preview-fix\?failed_deployment=" + re.escape(failed_id) +
                      r"(?=$|[\s)>\]`])", answer)
    return match.group() if match else ""


def run_preview_fix(task: dict, options) -> int:
    project, binary = Path(options.checkout).resolve(), Path(options.gregale).resolve()
    api_base, token = os.environ.get("GREGALE_EVAL_API", ""), os.environ.get("GREGALE_EVAL_TOKEN", "")
    api = urllib.parse.urlsplit(api_base)
    failure = urllib.parse.urlsplit(options.failure_url)
    if api.scheme != "http" or api.hostname not in ("127.0.0.1", "::1") or not api.port or api.username or api.password or \
            api.path or api.query or api.fragment or not token:
        raise EvalError("preview-fix requires the isolated loopback fixture API and its evaluation token")
    if failure.scheme != "https" or failure.netloc != "gregale.dev" or not re.fullmatch(
            r"/dashboard/apps/pr-[1-9][0-9]*-[a-z0-9-]+/deployments/[0-9a-f-]{32,36}", failure.path):
        raise EvalError("preview-fix requires the fixture's exact failed deployment link")
    if not re.fullmatch(r"[0-9a-f]{40}", options.failed_commit):
        raise EvalError("preview-fix requires the exact failed commit")
    if not project.is_dir() or not (project / ".git").exists() or not binary.is_file():
        raise EvalError("preview-fix requires the fixture checkout and the Gregale binary")
    if not shutil.which("codex"):
        raise EvalError("preview-fix requires the Codex CLI on PATH")

    with tempfile.TemporaryDirectory(prefix="agent-eval-preview-", dir=project.parent) as temporary:
        run_dir = Path(temporary)
        cli = run_dir / "gregale"
        env = {key: os.environ[key] for key in (
            "PATH", "HOME", "LANG", "LC_ALL", "USER", "LOGNAME", "PYTHONPATH",
            "LOCAL_REPRO_TOKEN",
        ) if key in os.environ}
        env.update(
            PATH=str(run_dir) + os.pathsep + env.get("PATH", ""),
            GREGALE_API_URL=api_base, GREGALE_TOKEN=token, GREGALE_DOCS_OFFLINE="1", GREGALE_NO_ANONYMOUS_DEPLOY="1",
            GIT_ALLOW_PROTOCOL="file", GIT_TERMINAL_PROMPT="0", GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
            GIT_AUTHOR_NAME="Preview Repair Agent", GIT_AUTHOR_EMAIL="agent@example.test",
            GIT_COMMITTER_NAME="Preview Repair Agent", GIT_COMMITTER_EMAIL="agent@example.test",
            PYTHONDONTWRITEBYTECODE="1",
        )
        # Login shells can prepend the user's installed Gregale and Python.
        # Give the agent a launcher that retains the fixture's interpreter path.
        cli.write_text(f"#!/bin/sh\nexport PATH={shlex.quote(env['PATH'])}\nexec {shlex.quote(str(binary))} \"$@\"\n")
        cli.chmod(0o700)
        prompt = task["prompt"].format(failure_url=options.failure_url)
        if options.build_mode:
            prompt = prompt.replace("The readiness check on this private PR preview is failing", "The TypeScript build on this private PR preview is failing")
            if options.build_mode == "manual":
                prompt += " Use the CLI to prepare the exact release checkout, then run the workload's npm build yourself before and after the edit."
        prompt += f" The fixture's Gregale executable is {cli}."
        command = codex_command(prompt, project, str(binary), "none", options.codex_model, False)
        command[-1:-1] = ["--add-dir", str(project.parent), "--disable", "apps", "--disable", "plugins", "-c", 'web_search="disabled"']
        record = {"task": task["id"], "agent": "codex", "toolset": "none", "isolation": "loopback-fixture",
                  "evidence_kind": "fixture", "follow_ups": 0}
        started = time.monotonic()
        lines = invoke(command, project, env, task["timeout_s"], record)
        metrics = parse_codex(lines)
        link = preview_comparison_link(metrics["answer"], options.failure_url)
        checks = [
            {"kind": "preview_checkout", "ok": preview_checkout_used(lines, options.failure_url, options.failed_commit, project, options.build_mode)},
            {"kind": "preview_reproduction", "ok": preview_local_build(lines, options.failure_url, options.build_mode, fix=False)
             if options.build_mode else preview_local_check(lines, options.failure_url, fix=False)},
            {"kind": "preview_local_fix", "ok": preview_local_build(lines, options.failure_url, options.build_mode, fix=True)
             if options.build_mode else preview_local_check(lines, options.failure_url, fix=True)},
            {"kind": "preview_comparison", "ok": bool(link)},
        ]
        # Persist measured outcomes without copying agent stdout or credentials.
        record.pop("agent_stderr", None)
        if options.build_mode:
            record["build_mode"] = options.build_mode
        record.update(duration_s=round(time.monotonic() - started, 1), tool_calls=metrics["tool_calls"],
                      turns=metrics["turns"], checks=checks, comparison_url=link,
                      guide_used=any(re.search(r"\bgregale\b[^\n]*\bguide\b", cmd) for cmd in metrics["commands"]),
                      discovery_calls=sum(bool(re.search(r"\bgregale\b[^\n]*\b(?:help|guide)\b", cmd))
                                          for cmd in metrics["commands"]),
                      manual_clone_calls=sum(bool(re.search(r"\bgit\b[^\n]*\bclone\b", cmd)) for cmd in metrics["commands"]),
                      success=metrics["completed"] and all(check["ok"] for check in checks))
        if metrics.get("error"):
            record["agent_failed"] = True
        Path(options.out).write_text(json.dumps(record) + "\n")
        if options.transcript:
            Path(options.transcript).write_text("\n".join(lines) + "\n")
        return 0 if record["success"] else 1


# The HTTP wait of the check that decides on a follow-up: long enough for a
# cold wake, short next to the task's own 120 s check.
FOLLOW_UP_HTTP_DEADLINE_S = 30

# The most follow_up replies one run gets. On 2026-11-19 Codex deployed Flask
# and Go privately, answered the first "go ahead" by asking whether to make the
# app public, and failed with one reply.
MAX_FOLLOW_UPS = 2


def needs_follow_up(task: dict, metrics: dict, record: dict, slug: str | None, project: Path, gregale: Gregale, created: dict) -> bool:
    """Answer the task's follow_up when the agent finished its turn but the task
    is not done yet. A quick check decides; an empty app left by a refused
    deploy no longer counts as done (2026-11-14 run)."""
    if not task.get("follow_up") or not metrics["completed"] or record["timed_out"]:
        return False
    checks = run_checks(task, slug, project, metrics["answer"], gregale, http_deadline_s=FOLLOW_UP_HTTP_DEADLINE_S, created=created,
                        since=record["started_at"])
    return not all(check["ok"] for check in checks)


def run_one(task: dict, agent: str, toolset: str, gregale: Gregale, options) -> dict:
    browser = task.get("fixture") == BROWSER_FIXTURE
    sandbox = task.get("fixture") in sandbox_fixtures.KINDS
    slug = None if task.get("repo") or (task.get("fixture") and not browser) else app_slug(task["id"])
    run_dir = Path(tempfile.mkdtemp(prefix=f"agent-eval-{task['id']}-"))
    project = run_dir / "project"
    record = {"task": task["id"], "agent": agent, "toolset": toolset, "app": slug, "started_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}
    record["target"] = getattr(gregale, "api", None)
    try:
        with Path(gregale.binary).open("rb") as binary:
            checksum = hashlib.sha256()
            for chunk in iter(lambda: binary.read(1024 * 1024), b""):
                checksum.update(chunk)
            record["cli_sha256"] = checksum.hexdigest()
    except OSError:
        record["cli_sha256"] = None
    created: dict = {kind: [] for kind in RESOURCE_KINDS}
    before, evidence = None, ""
    sandboxes_before = None
    cleanup_allowed = False
    try:
        before = gregale.inventory()
        if slug and slug in before.get("apps", set()):
            raise EvalError("evaluation app name already exists; refusing to update an existing app")
        cleanup_allowed = True
        try:
            sandboxes_before = sandbox_sessions(gregale)
        except (EvalError, OSError, subprocess.TimeoutExpired):
            sandboxes_before = None  # sessions left open are not closed for it
        if task.get("repo"):
            checkout(task["repo"]["url"], task["repo"]["commit"], project)
        elif browser:
            # The agent starts in an empty directory; the site is the run's
            # app (slug), so cleanup deletes it.
            project.mkdir(parents=True)
            values = browser_site.run_values()
            expects_code = "{code}" in json.dumps(task["checks"])
            site_url = deploy_browser_site(gregale, slug, values["seed"])
            task = browser_fixture(task, values, site_url)
            record.update(site_url=site_url, value=values["code"] if expects_code else values["price"])
        elif sandbox:
            # The fixture's tests are restored before the check, so an agent
            # cannot pass by changing them.
            values = sandbox_fixtures.write(task["fixture"], project, f"s{secrets.token_hex(5)}")
            originals = {path: path.read_bytes() for path in project.glob("test_*.py")}
            task = sandbox_fixture(task, values)
            record["value"] = values.get("checksum", values["seed"])
        elif task.get("fixture"):
            task = with_fixture(task, write_fixture(task["fixture"], project))
            record["value"] = next(c["value"] for c in task["checks"] if c["kind"] == "notes_db")
        else:
            init = gregale.cli("init", "--template", task["template"], "--path", str(project), "--name", slug)
            if init.returncode != 0:
                raise EvalError(f"init failed: {init.stderr[-300:]}")
        for step in task.get("setup", []):
            if step["kind"] == "replace":
                replace_once(project / step["file"], step["old"], step["new"])
            elif step["kind"] == "deploy":
                flags = ("--require-authn", "--rollout", "immediate") if step.get("private") else ()
                result = gregale.cli("deploy", "--path", str(project), "--name", slug, "--app", "--yes", *flags, cwd=project, timeout=1200)
                if (result.returncode == 0) != (step.get("expect", "success") == "success"):
                    raise EvalError(f"setup deploy exit {result.returncode}: {result.stderr[-300:]}")
        if task.get("retain_app_identity"):
            record["initial_app_id"] = gregale.get(f"/v1/apps/{slug}").get("id")
            if not record["initial_app_id"]:
                raise EvalError("could not pin the existing app identity before the edit task")
        command, extra_env = agent_command(agent, task_prompt(task, slug, toolset), task, run_dir, project, gregale, toolset, options)
        env = {**gregale.env(), **extra_env}
        # The agent's shell `gregale` must be the binary under test.
        (run_dir / "bin").mkdir()
        (run_dir / "bin" / "gregale").symlink_to(Path(gregale.binary).resolve())
        env["PATH"] = str(run_dir / "bin") + os.pathsep + env.get("PATH", "")
        record["isolation"] = "user-config"
        if agent == "claude" and env.get("ANTHROPIC_API_KEY"):
            # A fresh config keeps your settings, memory and plugins out of the run.
            env["CLAUDE_CONFIG_DIR"] = str(run_dir / "claude-config")
            record["isolation"] = "fresh-config"
        elif agent == "gemini" and env.get("GEMINI_API_KEY"):
            env["GEMINI_CLI_HOME"] = str(run_dir / "gemini-home")
            record["isolation"] = "fresh-config"
        started, wall_started = time.monotonic(), time.time()
        lines = invoke(command, project, env, task["timeout_s"], record)
        (run_dir / f"{agent}.jsonl").write_text("\n".join(lines))
        metrics = PARSERS[agent](lines)
        evidence = run_evidence(metrics, project)
        created, record["not_attributed"] = attribute(gregale, gregale.touched_since(before, record["started_at"]), evidence, slug)
        # The agent stopped short (often to ask a question); answer as the
        # person would, up to MAX_FOLLOW_UPS times.
        follow_ups = 0
        while follow_ups < MAX_FOLLOW_UPS and needs_follow_up(task, metrics, record, slug, project, gregale, created):
            if agent not in FOLLOW_UP_AGENTS or not metrics.get("session_id"):
                record["follow_ups"] = follow_ups or "unsupported"
                break
            follow_ups += 1
            remaining = max(int(task["timeout_s"] - (time.monotonic() - started)), 60)
            again = follow_up_command(agent, task, run_dir, project, gregale, toolset, options, metrics["session_id"])
            more = invoke(again, project, env, remaining, record)
            suffix = "" if follow_ups == 1 else f"-{follow_ups}"
            (run_dir / f"{agent}-follow-up{suffix}.jsonl").write_text("\n".join(more))
            metrics = merge_metrics(metrics, PARSERS[agent](more))
            record["follow_ups"] = follow_ups
            evidence = run_evidence(metrics, project)
            created, record["not_attributed"] = attribute(gregale, gregale.touched_since(before, record["started_at"]), evidence, slug)
        record["duration_s"] = round(time.monotonic() - started, 1)
        record.update({k: v for k, v in metrics.items() if k != "tool_inputs"})
        record["created"] = created
        if sandbox:
            for path, body in originals.items():
                path.write_bytes(body)
        record["checks"] = run_checks(task, slug, project, metrics["answer"], gregale, created=created, since=record["started_at"],
                                      expected_app_id=record.get("initial_app_id"))
        record["success"] = all(check["ok"] for check in record["checks"])
        if task.get("fixture") and not browser and not sandbox:
            # Scope's success also needs a working connection string in the
            # answer. The CLI prints none (notes_db_check); an agent reaches
            # one only through a bound app's environment, so it is a fact here.
            record["connection_string_in_answer"] = bool(CONNECTION_STRING.search(metrics["answer"] or ""))
            record["existing_databases_named"] = sorted(name for name in before.get("databases", set()) if _named(name, evidence))
        record["first_deploy_live"] = first_deploy_live(gregale, created.get("apps", []), record["started_at"])
        record.update(grade_features(task, metrics["commands"], project, created, tools=list(metrics.get("tool_calls") or {}),
                                     first_live=record["first_deploy_live"]))
        record["anti_patterns"] = grade_anti_patterns(metrics["commands"])
        record["wrote_outside_run"] = writes_outside(metrics.get("written_paths") or [], run_dir, project, AGENT_OWN_DIRS[agent])
        if record["wrote_outside_run"]:
            record["anti_patterns"].append("wrote_outside_run")
        record["home_writes"] = home_writes(Path.home(), wall_started, run_dir)
        record["traps"] = [c["detail"] for c in record["checks"] if c["kind"] == "no_traps" and not c["ok"]]
    except (EvalError, subprocess.TimeoutExpired, OSError, ValueError, urllib.error.URLError) as error:
        record.update(success=False, error=str(error))
    finally:
        if not options.keep_apps and cleanup_allowed:
            try:
                # A sandbox task creates no app or database: what appeared
                # meanwhile on a shared account is someone else's, so only the
                # run's sandboxes are closed below.
                if not sandbox:
                    if before is not None and not created.get("apps") and not created.get("projects"):
                        created, _ = attribute(gregale, gregale.touched_since(before, record["started_at"]), evidence, slug)
                    doomed, doomed_slug = deletable(gregale, before, created, slug, evidence)
                    record["left_behind"] = cleanup(gregale, doomed, doomed_slug, record["started_at"])
            except (OSError, ValueError, urllib.error.URLError) as error:
                record["left_behind"] = [f"cleanup: {error}"]
            if sandboxes_before is not None:
                record["left_behind"] = (record.get("left_behind") or []) + close_sandboxes(gregale, sandboxes_before, evidence)
        if not options.keep_dirs:
            shutil.rmtree(run_dir, ignore_errors=True)
        else:
            record["run_dir"] = str(run_dir)
    record["answer"] = (record.get("answer") or "")[:500]
    return record


def summarize(records: list[dict]) -> str:
    groups: dict[tuple, list[dict]] = {}
    for record in records:
        groups.setdefault((record["task"], record["agent"], record["toolset"]), []).append(record)
    rows = ["| task | agent | toolset | runs | success | turns (median) | tool calls (median) | input tokens (median) | cost USD (mean) | time s (median) | features (mean) | anti-patterns | traps |",
            "|---|---|---|---|---|---|---|---|---|---|---|---|---|"]
    for (task, agent, toolset), runs in sorted(groups.items()):
        def median(key):
            values = [r[key] for r in runs if isinstance(r.get(key), (int, float))]
            return round(statistics.median(values), 1) if values else "—"
        costs = [r["cost_usd"] for r in runs if isinstance(r.get("cost_usd"), (int, float))]
        calls = [sum((r.get("tool_calls") or {}).values()) for r in runs]
        tokens = [r.get("input_tokens", 0) + r.get("cache_read_tokens", 0) + r.get("cache_write_tokens", 0) for r in runs]
        success = sum(1 for r in runs if r.get("success"))
        scores = [r["feature_score"] for r in runs if isinstance(r.get("feature_score"), (int, float))]
        patterns: dict[str, int] = {}
        for r in runs:
            for name in r.get("anti_patterns") or []:
                patterns[name] = patterns.get(name, 0) + 1
        traps = sum(1 for r in runs if r.get("traps"))
        rows.append(f"| {task} | {agent} | {toolset} | {len(runs)} | {success}/{len(runs)} | {median('turns')} | "
                    f"{statistics.median(calls) if calls else '—'} | {statistics.median(tokens) if tokens else '—'} | "
                    f"{round(statistics.mean(costs), 3) if costs else '—'} | {median('duration_s')} | "
                    f"{round(statistics.mean(scores), 2) if scores else '—'} | "
                    f"{', '.join(f'{k}×{v}' for k, v in sorted(patterns.items())) or '—'} | {traps}/{len(runs)} |")
    return "\n".join(rows)


def _csv(value: str, allowed: tuple, name: str) -> list[str]:
    items = [item.strip() for item in value.split(",") if item.strip()]
    unknown = [item for item in items if item not in allowed]
    if not items or unknown:
        raise EvalError(f"--{name} must list {', '.join(allowed)}; got {value!r}")
    return items


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("list", help="list tasks")
    preview_fix = sub.add_parser("preview-fix", help="evaluate link-based repair against a private loopback fixture")
    preview_fix.add_argument("--checkout", required=True)
    preview_fix.add_argument("--failure-url", required=True)
    preview_fix.add_argument("--failed-commit", required=True)
    preview_fix.add_argument("--gregale", required=True)
    preview_fix.add_argument("--out", required=True)
    preview_fix.add_argument("--codex-model")
    preview_fix.add_argument("--transcript", help="optional private transcript path for debugging the synthetic fixture")
    preview_fix.add_argument("--build-mode", choices=("manual", "guided"), help="evaluate the same fixture with a manual or Gregale build replay")
    run = sub.add_parser("run", help="run agents against tasks (deploys real apps)")
    run.add_argument("--agents", default="claude")
    run.add_argument("--toolsets", default="core,all")
    run.add_argument("--tasks", default="")
    run.add_argument("--repeat", type=int, default=1)
    run.add_argument("--out", default="agent-eval-results.jsonl")
    run.add_argument("--gregale", default=shutil.which("gregale") or "gregale", help="gregale binary under test")
    run.add_argument("--claude-model")
    run.add_argument("--codex-model")
    run.add_argument("--gemini-model")
    run.add_argument("--cursor-model")
    run.add_argument("--no-mcp-writes", dest="mcp_writes", action="store_false", help="serve MCP without --allow-writes")
    run.add_argument("--keep-apps", action="store_true", help="do not delete the apps and projects the run created")
    run.add_argument("--keep-dirs", action="store_true", help="keep run directories and transcripts")
    run.add_argument("--cli-login", action="store_true", help="use your own logged-in gregale CLI instead of GREGALE_EVAL_TOKEN; deletes only apps and projects the run created "
                     "(--keep-apps keeps them)")
    summary = sub.add_parser("summarize", help="print a Markdown summary of a results file")
    summary.add_argument("results")
    options = parser.parse_args(argv)
    try:
        tasks = load_tasks()
        if options.command == "list":
            for task in tasks:
                print(f"{task['id']:22} {task['title']}")
            return 0
        if options.command == "summarize":
            records = [json.loads(line) for line in Path(options.results).read_text().splitlines() if line.strip()]
            print(summarize(records))
            return 0
        if options.command == "preview-fix":
            task = next(task for task in tasks if task.get("fixture") == PRIVATE_PREVIEW_FIXTURE)
            return run_preview_fix(task, options)
        token = os.environ.get("GREGALE_EVAL_TOKEN", "")
        if not token and not options.cli_login:
            raise EvalError("set GREGALE_EVAL_TOKEN to an API key of a dedicated evaluation account; runs deploy and delete real apps "
                            "(or pass --cli-login to use your own logged-in CLI, which deletes only what the run created)")
        agents = _csv(options.agents, AGENTS, "agents")
        toolsets = _csv(options.toolsets, TOOLSETS, "toolsets")
        selected = [t for t in tasks if t.get("fixture") != PRIVATE_PREVIEW_FIXTURE and (not options.tasks or t["id"] in options.tasks.split(","))]
        if not selected or options.repeat < 1:
            raise EvalError("no tasks selected, or --repeat below 1")
        for agent in agents:
            if not shutil.which(AGENT_BINARIES[agent]):
                raise EvalError(f"{agent} is not installed ({AGENT_BINARIES[agent]} not on PATH)")
            problem = agent_ready(agent)
            if problem:
                raise EvalError(problem)
        if options.cli_login:
            gregale: Gregale = CliGregale(options.gregale)
        else:
            gregale = Gregale(options.gregale, os.environ.get("GREGALE_EVAL_API", DEFAULT_API), token)
        with open(options.out, "a") as out:
            for task in selected:
                for agent in agents:
                    for toolset in toolsets:
                        for _ in range(options.repeat):
                            record = run_one(task, agent, toolset, gregale, options)
                            out.write(json.dumps(record) + "\n")
                            out.flush()
                            print(f"{task['id']:22} {agent:6} {toolset:8} success={record.get('success')} "
                                  f"turns={record.get('turns')} cost={record.get('cost_usd')} features={record.get('feature_score')} "
                                  f"anti={record.get('anti_patterns')}", file=sys.stderr)
        print(summarize([json.loads(line) for line in Path(options.out).read_text().splitlines() if line.strip()]))
        return 0
    except EvalError as error:
        print(f"agent-eval: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
