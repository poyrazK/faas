# ADR-20261212122259 · Sandbox files watch

- **Status:** accepted
- **Date:** 2026-11-29 (renumbered 2026-12-12: written as ADR-20261129150000,
  an ID main gave the Data API MCP tools ADR first)
- **Amends:** ADR-20261027090013 §4 (sandbox data plane) and §12 (the E2B
  shims refused `files.watchDir`).

## Context

E2B code that watches a directory (`files.watchDir` in TypeScript,
`files.watch_dir` in Python) fails on Gregale: both shims refuse it and tell
the caller to poll `files.list` or run a watcher as a background command.
Agents that react to files a tool writes (a build's output, a test report,
a generated patch) are the main users, and polling misses short-lived files
and costs a call per poll.

## Decision

1. **Guest op `file_watch`.** guest-init watches a workspace directory with
   inotify, recursively when asked, and streams changes as a new guest frame
   type, `FrameEvent` (12), carrying JSON batches. The first frame says the
   watch is ready, so a change made after it is seen. Changes in one 50 ms
   window go out together, in order; a change that repeats the name's last
   one in the window is sent once (create, remove, create keeps all three).
   A directory that appears under a recursive watch is reported with what
   it already holds, since those entries raised no event of their own. More
   than 1,000 in a window, or a kernel queue overflow, is counted
   as `dropped`. The watch ends on its timeout, when the directory is
   removed or moved away (`removed`), or when the caller hangs up.
2. **Confinement.** The path goes through the same workspace check as every
   files call. Every directory is opened through the workspace's `os.Root`
   and watched by its `/proc/self/fd` path, and a recursive walk does not
   follow symlinks, so no link points a watch outside the workspace. The
   watched path itself must be a directory, not a link to one.
3. **Bounds.** A watch follows at most 8,192 directories (deeper trees are
   refused at the start; directories created past it are reported but not
   followed, counted as `unwatched`). A session runs at most 8 watches at
   once, inside its 64 concurrent operations. Event types are E2B's:
   `create`, `write`, `remove`, `rename` (the old name; the new name is a
   `create`), `chmod`.
4. **Data-plane route.** `GET /v1/sandboxes/{id}/files:watch?path=&recursive=&timeout_ms=`
   answers server-sent events: `ready`, one `change` per change
   (`{name, type, is_dir}`, `name` relative to the watched directory),
   `dropped`, then `end` (`{reason, events, dropped}`) or `error`. A
   `: keepalive` comment every 15 s keeps the edge and proxies from closing
   an idle stream. `timeout_ms` defaults to 60 s, as E2B's does; 0 means the
   plan's longest command (`SandboxExecTimeoutMaxSec`, carried in the data
   token), and more than that is refused with the limit and the value.
5. **Activity.** A watch is a running call: like a long command, it keeps
   the session from freezing or pausing while it is open, and the session's
   running seconds are billed as usual. The timeout bound above is what
   stops a forgotten watch from holding a session awake.
   *Amended by ADR-20261218140941 (slice 4):* a watch opened with
   `passive=true` is not activity: vmmd neither counts it nor thaws or
   resumes the session for it, and the session freezes and pauses under it.
6. **Shims.** The TypeScript `watchDir(path, onEvent, {recursive, timeoutMs,
   onExit, signal})` resolves once the watch is ready and returns a handle
   whose `stop()` ends it. The Python `watch_dir(path, recursive=, timeout=)`
   returns a handle whose `get_new_events()` returns the changes since the
   last call and whose `stop()` ends it; its `timeout` defaults to 60 s, as
   E2B's and the TypeScript shim's do, so a handle never stopped does not
   keep the session active for the plan's whole command time. `stop()` shuts
   the socket down to wake the reader at once.

## Compatibility

`file_watch` is a new op and `FrameEvent` a new frame type. vmmd relays
every guest frame type unchanged, so only `sandboxproto.Client.Wait` learns
the new type. A session restored from an image or warm snapshot older than
this change, or reached through an older vmmd, refuses the op as unknown;
the route answers that as `sandbox_unsupported`, telling the caller to start
a new session. Deploy order is the usual one: runtime (guest-init in the
base image) last, so a new route never reaches a guest that has the op
without a vmmd and gateway that relay it.

## Not yet

Watching paths outside `/workspace`, a polling watcher on the server (E2B's
newer `createWatcher` / `getWatcherEvents`), and MCP tools for watches.
