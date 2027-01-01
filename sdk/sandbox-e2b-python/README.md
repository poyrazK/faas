# gregale-sandbox-e2b

An E2B-compatible Python client for Gregale sandbox sessions. Code written against the E2B Python SDK moves by changing the import and the API key; supported calls keep their names and arguments. It uses only the standard library.

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client). Written from E2B's public documentation; it copies no E2B code, and "E2B" is used only to describe compatibility. The TypeScript twin is [`@gregale/sandbox-e2b`](https://github.com/poyrazK/faas/tree/main/sdk/sandbox-e2b).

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

[The migration guide](https://github.com/poyrazK/faas/blob/main/docs/sandbox-migration.md) lists every call and difference. In short:

- `AsyncSandbox` is the async twin: `sbx = await AsyncSandbox.create(...)` (or `async with await AsyncSandbox.create(...) as sbx`), and every `Sandbox` method is a coroutine except `get_host`, `get_tcp_address` and `preview_token`. It runs the same client in a thread pool of its own (`aio.MAX_THREADS`, 128), so a command you `wait()` on holds a thread until it ends. `on_stdout` and the other handlers may be plain or `async def`; both run on your event loop. Cancelling `create`, `create_many` or `fork` closes the sessions it started; cancelling `wait()` stops following the command, which keeps running. Times are in seconds, as in E2B's Python SDK. `AsyncSandbox.list_checkpoints`, `get_checkpoint` and `delete_checkpoint`, and `AsyncVolume` (Volume's methods), are the async twins of the Gregale-only checkpoint and volume calls.
- `get_host(port)` answers only for exposed ports: pass `ports=` to `create`, or call `sandbox.expose_port(port)`.
- `sandbox.expose_port(5432, tcp=True)` also gives the port a public TCP port (Gregale only); `sandbox.get_tcp_address(5432)` answers its `host:port`.
- `sandbox.expose_port(3000, allowed_ips=["203.0.113.0/24"])` lets only those addresses reach the port (Gregale only, paid plans).
- Files inside `/workspace` use Gregale's files API; other paths go through commands and are capped at 256 KB.
- The default network mode is `registries`; `allow_internet_access=False` is `none`.
- A background command's `on_stdout`/`on_stderr` run while you `wait()` on it or iterate it.
- `Sandbox.create("code-interpreter")` boots the code interpreter: `run_code` runs Python in a Jupyter kernel and returns an `Execution` (results with `text`, `png`, `html`, ..., logs, error, `execution_count`); `create_code_context`, `list_code_contexts`, `restart_code_context` and `remove_code_context` manage kernels.
- `Sandbox.create(envs=...)` sets the envs in the session once it runs (`PUT .../env`, kept in the session's memory only), so `Sandbox.connect` from another process sees them; `sandbox.set_envs(envs)` replaces them.
- `pty.create(PtySize(rows, cols))` starts a login shell on a terminal as a background command; `send_stdin`, `resize` and `kill` drive it, and its output comes from iterating the handle (the third item) or `handle.wait(on_pty=...)`. Background commands take input with `commands.send_stdin` and `close_stdin`; a foreground command takes none.
- `pause`/`beta_pause` work on sessions created with `kind="persistent"` (memory and `/workspace` kept; `Sandbox.connect` resumes); `fork(n)` is Gregale-only. In a fork, commands see `GREGALE_FORKED_FROM`, and a background command run with `reseed_on_fork=True` gets `SIGUSR2` to reseed its own random state. An ephemeral session freezes on its own instead.
- A session that writes a named volume and paused on a node that is gone for 30 minutes refuses `Sandbox.connect` with `VolumeVersionBehindException`. Wait for the node, or pass `accept_older_volume_versions=True` to boot on the newest stored version without its memory (its newer writes are lost).
- Gregale only: `sandbox.sync('./repo', to=..., direction='both', on_conflict='fail', dry_run=False)` keeps a local directory and a `/workspace` directory in step (ADR-20261218140941): two-way by default, three-way against the base the last sync agreed on (the same file `gregale sandbox session sync` keeps, so the two can take turns). A path both sides changed fails the sync and comes back in `result.conflicts` with nothing changed; `on_conflict='local' | 'remote' | 'keep-both'` resolves it. A sync that would lose more than 50 files on one side, or over a quarter of the synced files, changes nothing and reports them in `result.held_deletes`; `allow_deletes=True` makes the deletes. A text file under 256 KiB edited on both sides is merged when the edits are on different lines (`result.merged`; `merge=False` makes it a conflict). The local files a sync replaces or deletes are kept for 7 days: `undo_sync('./repo', from_id=result.kept_as)` brings them back, and `kept_syncs('./repo')` lists those syncs. It skips `.git`, `node_modules/` and the like, and what Git ignores there: `.gitignore` files, those of the directories above in the same repository included, `.git/info/exclude` and your global ignore file. `.gregaleignore` files work the same way. A file or directory you may not read is left out on both sides and listed in `result.skipped`. A `.gitignore` or `.gregaleignore` you may not read stops the sync, as the files it names could be secrets. On Windows, a link from the sandbox takes Developer Mode or an administrator; without them it is left out and listed there too, and the executable bit of a script is kept as it is in the sandbox. Empty directories are made and removed too, with a session started since the sandbox image learned of them. An edit to a file of 256 KiB or more the sandbox already has sends only the chunks around it, either way (`result.pushed.chunks`). A sync holds up to `SYNC_MAX_TRANSFER_BYTES` (1 GiB) of changed files in memory; the CLI streams bigger ones and adds the git fast path. `with sandbox.sync_watch('./repo', on_sync=..., on_error=...) as watch:` takes the same options and syncs again whenever either side changes, on a background thread, until `watch.stop()`, the end of the block or the session's end (`watch.running`, `watch.error`). It does not keep the session awake; a local change resumes a paused one. `await asbx.sync(...)` and `await asbx.sync_watch(...)` on `AsyncSandbox`. The first sync of a fork, or of a session started from a checkpoint, starts from the last sync of the session it came from (`inherited_from`), so an edit made in the fork is not a conflict. `sandbox.run_synced("./repo", "pytest")` syncs, runs the command in the synced directory and syncs again, answering `before`, `command` and `after`; a failing command is in `command`, not raised. `only=["src", SyncSelected(path, version)]` syncs just those files or directories and lists the other changes in `result.left_out`; with the `version` a dry run planned, it raises if the sandbox changed the file since.
- Gregale only: `fork.transfer_to(sandbox, dir=..., on_conflict='fail', only=..., dry_run=False)` brings a sandbox's file changes into another, such as a fork's work back into its source, without a local directory (`await` it on `AsyncSandbox`). Only files changed since the two last had the same files are written or deleted. A text file edited in both is merged when the edits are on different lines; any other file changed in both comes back in `result.conflicts` with nothing changed, and `on_conflict='from' | 'to'` picks a side. One call compares up to 50,000 files and sends up to 256 MiB of changes; the CLI's `gregale sandbox session transfer` takes more.
- Gregale only: checkpoints and named volumes (ADR-20261209094558, while released to the account). `sandbox.create_checkpoint(name)` waits until ready; `Sandbox.create(checkpoint=...)` starts from one; `Sandbox.list_checkpoints()`, `get_checkpoint(name)`, `delete_checkpoint(name)` manage them. `Volume.create(name, size_gb=...)`, `get`, `list`, `list_versions`, `publish`, `grow` and `delete` manage named volumes; `Sandbox.create(volumes=[VolumeAttach(...)])` attaches them. `Volume.rollback(name, version)` makes a volume one of its stored versions again, and `diff(name, from_version, to_version=None)` lists what differs between two. `list_files`, `read_file`, `write_file` (up to 64 MiB), `delete_file`, `move_file` and `make_dir` reach a volume's files without a session; each change waits until the volume has it unless `wait=False`. Not released to the account, calls raise `UnsupportedException` or `NotFoundException`.
- `Desktop.create(resolution=(1280, 800))` (Pro and Scale) is E2B Desktop's sandbox: `screenshot()`, `left_click(x, y)`, `write`, `press(["ctrl", "c"])`, `scroll`, `drag`, `launch("chromium", url)`, windows, and `stream.get_url(view_only=...)` for the noVNC live view behind a private preview token. Every action runs `gregale-desktop` in the session as an argv, never shell text.
- `files.watch_dir` watches inside /workspace; the handle's `get_new_events()` returns the changes since the last call (ADR-20261212122259).
- Gregale only: `Sandbox.get_or_create("reviewer", ...)` returns the account's open session of that name or creates it, and `sandbox.set_lifetime(seconds)` moves its end, counted from its start and within the plan's longest. `credentials` take `allow` rules and the uses `npm`, `model` and `forward` (ADR-20261224200000).
- `get_metrics(start, end)` returns a running session's 5-second samples of the last hour; a session that is not running returns `[]` and is never resumed (ADR-20261214155209).
- `Template()` writes an image in code: `Sandbox.create(Template().from_python_image("3.13").apt_install("ffmpeg"))` builds it the first time and reuses it after that. `Template.build(template, name)`, `list`, `exists` and `delete` manage templates (`AsyncTemplate` for asyncio). Building needs a key with `deploy:write`.
- Unsupported calls (`pause` on an ephemeral session, E2B's ready-made MCP servers) raise `UnsupportedException` naming the call and the alternative.

Gregale options: `network`, `ram_mb`, `lifetime`, `ports`, `port_visibility`, `snapshot_id`, `folders` ([share a folder between sessions](https://github.com/poyrazK/faas/blob/main/docs/sandbox-folders.md)), `ready_timeout`, `api_base` (default `GREGALE_API_BASE`, then `https://api.gregale.dev`).

Tests: `make test-sandbox-e2b-python` (Python 3.12+).
