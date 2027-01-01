# ADR-20270101094500: Sandbox files anywhere, more code languages, and live output

- **Status:** proposed (owner picked the three items 2027-01-01)
- **Date:** 2027-01-01
- **Deciders:** owner
- **Amends:** ADR-20261027090013 (§3 files confined to the workspace; step 14 Python only, no per-run environment)

## Context

Code moved from E2B still met three differences in everyday calls:

1. The files API stopped at `/workspace`. The E2B clients read and wrote other paths through a shell command, 256 KB at most, and could not list, stat or rename there. E2B's own examples use `/home/user`, which did not exist.
2. Terminal and background output was polled every 200 ms.
3. The code interpreter ran Python only, and a run could not carry its own environment variables.

## Decision

### 1. Files anywhere, with the caller's permissions

A files request (`/files`, `files:list`, `files:stat`, `files:mkdir`, `files:rename`, `files:remove`) whose path is absolute and outside `/workspace` now acts on the guest's root filesystem. `run_as` (`user`, the default, or `root`) says whose permissions apply, as it does for a command. Relative paths and paths inside `/workspace` behave as before and ignore `run_as`.

This gives a caller nothing new: a session token can already run any command as root in the same guest. Nothing on the host reads the guest's filesystem.

- **guest-init must not be led by a link.** It is root, and the sandboxed code can plant links. `os.Root`, which confines the workspace, refuses the absolute links a root filesystem is full of. So the guest runs the operation with the session user's filesystem identity (`setfsuid`, `setfsgid`, no supplementary groups), and the kernel refuses what that user may not reach. The identity belongs to one thread, which ends with the call. The process's first thread cannot end, so a call never runs on it.
- **Wire.** `Request.Filesystem`, set by the gateway. A guest or vmmd from before it refuses the field, which the gateway answers as 422 `sandbox_unsupported`; no older guest can take the path for a workspace one.
- **Refusals.** The new code `sandbox_permission_denied` (403) is the kernel's. A device, FIFO or socket is `sandbox_unsupported`. A rename between filesystems is `sandbox_unsupported` too; the E2B clients then run `mv`.
- **Answers.** Paths outside are absolute, and entries carry `owner` and `group`.
- **`/home/user`** is a link to the session user's home, `/home/app`, made at boot unless the image has its own. A named volume mounted at `/home/user` gets a directory of its own instead, so it never covers the home; so do volumes under both paths.
- **Still inside `/workspace` only:** file watches, file links, range reads, search, edit, sync and snapshots.

### 2. Output is waited for

Nothing changes on the server: `GET …/exec/{handle}` already takes `wait_for=output`. The E2B clients now use it, so output arrives as it is written. They poll every 200 ms as before when the session started before waits existed (no `waited_for` in the answer) or when other clients hold all of its waits (`sandbox_busy`). After output they pause 25 ms, so a command that writes without stopping does not cause a request per line.

### 3. JavaScript, TypeScript and Bash

`language` is `python` (default), `javascript` (`js`), `typescript` (`ts`) or `bash`, on a run and on a new context. A run without a context goes to its language's default context; a run that names both is refused, because a context has its own language. Each context is still one Jupyter kernel and counts against `SandboxCodeContextsMax`.

- **Bash** is `bash_kernel`, over IPC sockets like Python. It merges stderr into stdout. A failed command is an error named `ExitCode` whose value is the code. `exit` ends the shell and the next run gets a new one with the session's environment. A variable the shell holds read-only, such as `UID`, keeps its value.
- **JavaScript and TypeScript** are Deno's kernel, which takes both, so they share a default context. `require` is defined for code written for Node. What differs from the other kernels:
  - It speaks TCP only. It listens on loopback ports and ignores a message not signed with the key in its private connection file.
  - It cannot be interrupted. A run past its timeout restarts the kernel, and the run says so with a `ContextReset` error: its variables are lost.
  - It can send a run's value just after it reports that the run ended (1 run in 25), so a run that showed neither a value nor an error waits 100 ms for one.
- **The image** pins Deno's own 2.9.10 release by checksum. Wolfi's package (2.8.2) has a kernel that never sends a run's value.
- **`envs` on a run** are its own variables over the session's, gone for the next run (`code_env` on the wire, refused by older guests as above).
- An image from before this has no such default contexts, and answers `sandbox_unsupported`.

R and Java are left out: their kernels add hundreds of megabytes to an image every code session pulls.

## Alternatives

- **Confine with a second `os.Root` at `/`.** It refuses absolute links, so `/bin`, `/etc/resolv.conf` and most of a real root filesystem would fail.
- **Run a helper process as the user.** The same permissions for a process start per call and a second protocol.
- **A WebSocket for terminals.** E2B streams over HTTP/2. Waiting reads give the same latency with no new connection type to drain, authorize or resume.
- **Node's own kernel for JavaScript.** IJavascript needs a native ZeroMQ build, and TypeScript needs another kernel.

## Consequences

- The code interpreter image grows by about 100 MB for Deno, and a JavaScript context uses about 200 MB of the session's memory.
- Release order does not matter: each old part refuses what it does not know, and the clients fall back to what they did before.
- A person can now change system files through the files API with `run_as: root`. As with a root command, the change stays in that session.

## Tests

- Driver: 22 tests in the built image, as the session's user with no network and a read-only root filesystem. They include 60 JavaScript runs that must each return a value.
- guest-init: reads, writes, lists and renames outside the workspace; as root on Linux, that the session's user reaches nothing extra by a path or a planted link, and that no changed thread is left.
- Gateway and both E2B clients: routing, older guests, and waiting against polling.
- Real VMs: `TestMetalSandboxFilesAnywhere` and the language and environment steps of `TestMetalSandboxCodeInterpreter`.
