# gregale-sandbox-e2b

An E2B-compatible Python client for Gregale sandbox sessions. Code written against the E2B Python SDK moves by changing the import and the API key; supported calls keep their names and arguments. It uses only the standard library.

> Not published yet. Sandbox sessions are behind the internal agents capability until launch (ADR-20261027090013 §12). Written from E2B's public documentation; it copies no E2B code, and "E2B" is used only to describe compatibility. The TypeScript twin is `sdk/sandbox-e2b`.

```python
from gregale_sandbox_e2b import Sandbox

with Sandbox.create(timeout=300, ports=[3000]) as sbx:  # GREGALE_API_KEY
    sbx.files.write("app/main.py", "print('hi')")
    print(sbx.commands.run("python3 app/main.py").stdout)
    server = sbx.commands.run("python3 -m http.server 3000", background=True)
    print(f"https://{sbx.get_host(3000)}", sbx.preview_token(3000))
    server.kill()
```

Gregale extension: the sandbox browser (ADR-20261201180101). E2B has no browser call; `browser()` starts headless Chromium and hands back its DevTools endpoint, privately, for playwright-python or browser-use:

```python
from playwright.sync_api import sync_playwright

with Sandbox.create(network="web", ram_mb=1024, browser=True) as sbx:
    b = sbx.browser()
    with sync_playwright() as p:
        page = p.chromium.connect_over_cdp(b.cdp_url, headers=b.headers).contexts[0].new_page()
        page.goto("https://example.com")
    print(sbx.files.list("downloads"))  # files the browser downloaded
```

`docs/sandbox-migration.md` lists every call and difference. In short:

- Synchronous only: `Sandbox`, not `AsyncSandbox`. Times are in seconds, as in E2B's Python SDK.
- `get_host(port)` answers only for exposed ports: pass `ports=` to `create`, or call `sandbox.expose_port(port)`.
- `sandbox.expose_port(5432, tcp=True)` also gives the port a public TCP port (Gregale only); `sandbox.get_tcp_address(5432)` answers its `host:port`.
- Files inside `/workspace` use Gregale's files API; other paths go through commands and are capped at 256 KB.
- The default network mode is `registries`; `allow_internet_access=False` is `none`.
- A background command's `on_stdout`/`on_stderr` run while you `wait()` on it or iterate it.
- `Sandbox.create("code-interpreter")` boots the code interpreter: `run_code` runs Python in a Jupyter kernel and returns an `Execution` (results with `text`, `png`, `html`, ..., logs, error, `execution_count`); `create_code_context`, `list_code_contexts`, `restart_code_context` and `remove_code_context` manage kernels.
- `Sandbox.create(envs=...)` sets the envs in the session once it runs (`PUT .../env`, kept in the session's memory only), so `Sandbox.connect` from another process sees them; `sandbox.set_envs(envs)` replaces them.
- `pty.create(PtySize(rows, cols))` starts a login shell on a terminal as a background command; `send_stdin`, `resize` and `kill` drive it, and its output comes from iterating the handle (the third item) or `handle.wait(on_pty=...)`. Background commands take input with `commands.send_stdin` and `close_stdin`; a foreground command takes none.
- `pause`/`beta_pause` work on sessions created with `kind="persistent"` (memory and `/workspace` kept; `Sandbox.connect` resumes); `fork(n)` is Gregale-only. In a fork, commands see `GREGALE_FORKED_FROM`, and a background command run with `reseed_on_fork=True` gets `SIGUSR2` to reseed its own random state. An ephemeral session freezes on its own instead.
- `Desktop.create(resolution=(1280, 800))` (Pro and Scale) is E2B Desktop's sandbox: `screenshot()`, `left_click(x, y)`, `write`, `press(["ctrl", "c"])`, `scroll`, `drag`, `launch("chromium", url)`, windows, and `stream.get_url(view_only=...)` for the noVNC live view behind a private preview token. Every action runs `gregale-desktop` in the session as an argv, never shell text.
- `files.watch_dir` watches inside /workspace; the handle's `get_new_events()` returns the changes since the last call (ADR-20261212122259).
- `get_metrics(start, end)` returns a running session's 5-second samples of the last hour; a session that is not running returns `[]` and is never resumed (ADR-20261214155209).
- Unsupported calls (`pause` on an ephemeral session, MCP) raise `UnsupportedException` naming the call and the alternative.

Gregale options: `network`, `ram_mb`, `lifetime`, `ports`, `port_visibility`, `snapshot_id`, `ready_timeout`, `api_base` (default `GREGALE_API_BASE`, then `https://api.gregale.dev`).

Tests: `make test-sandbox-e2b-python` (Python 3.12+).
