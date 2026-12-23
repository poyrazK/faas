# `binary` runtime

One statically linked Linux executable, in any compiled language (Rust,
Zig, C, C++, Go, …), served as a function. You supply a Dockerfile that
builds the executable; Gregale keeps only that file and runs it behind the
same runner, request contract and lifecycle as a
[`go124` function](go124.md).

`binary` is a function runtime. A long-running server that ships its own
Dockerfile is already an ordinary app and needs no runtime.

## Deploy

```bash
gregale deploy --function --runtime binary
```

or start from the Rust template, which records `runtime: binary` in
`gregale.yaml`:

```bash
gregale init --template function-rust --path ./hello-rust
cd hello-rust && gregale deploy
```

The runtime is never inferred from source: a Dockerfile alone deploys as
an app. A `binary` deploy without a Dockerfile at the source root is
rejected (`Dockerfile required`); a Dockerfile on any other function
runtime is rejected too (`Dockerfile functions unsupported`).

## Build contract

Gregale builds the Dockerfile in an isolated build VM, with the usual build
limits (2 vCPU, 2048 MB, 15 min). From the resulting image it takes exactly
one file:

1. The program named by the image's `ENTRYPOINT` (or `CMD` when there is
   no entrypoint). A relative path resolves against `WORKDIR`, default
   `/app`.
2. It must be a literal path, with no shell expression, and must resolve
   inside `/app`. Symlinks are followed only inside the image.
3. The file is copied to `/app/handler`. Everything else in the image is
   discarded, so the executable must not depend on files, libraries or a
   dynamic loader from its build image.

A multi-stage Dockerfile ending in `FROM scratch` with
`COPY --from=build … /app/handler` and `ENTRYPOINT ["/app/handler"]` is the
intended shape; the `function-rust` template is one:

```dockerfile
FROM rust:1.90-alpine AS build
RUN apk add --no-cache musl-dev
WORKDIR /src
COPY Cargo.toml Cargo.lock ./
COPY src ./src
RUN cargo build --release --locked

FROM scratch
COPY --from=build /src/target/release/handler /app/handler
ENTRYPOINT ["/app/handler"]
```

Build for Linux x86_64 and link statically: a musl target for Rust and
C/C++, `-target x86_64-linux-musl` for Zig, `CGO_ENABLED=0` for Go. Your
plan's app layer limit applies to the executable.

## Function contract

The same as `go124` functions, see
[the go124 function contract](go124.md#function-contract): the runner is the
HTTP server, and it talks to your executable over stdin and stdout, one JSON
request envelope per line in and one response envelope per line out.

- **Persistent handlers.** An executable that contains the bytes
  `FAAS_PERSISTENT_PROTOCOL_V1`, and writes `{"__faas_ready":true}` as its
  first stdout line when `FAAS_PERSISTENT_WORKER=1`, is started before the
  instance is ready and reused for every request; up to four processes serve
  concurrent requests. Any other executable runs once per request. See
  [the protocol](go124.md#the-protocol-without-the-sdk).
- **Snapshot restore.** A compiled program has no reseed hook, so on every
  restore the runner replaces its handler processes before the instance
  serves traffic. Restored instances never share random state.
- **Output.** stdout carries only response envelopes; log to stderr, which
  reaches `gregale logs`.

The handler's environment has `FAAS_RUNTIME=binary`.

## Runtime base

`binary` functions run on the same shared base as `go124`, so the disk cost
per app is the executable alone. That base ships a libc, but it is not part
of the contract: a dynamically linked executable may start today and break
when the base changes.

## Failure modes

| Symptom | Cause | Fix |
|---|---|---|
| `Dockerfile required` | `runtime: binary` without a Dockerfile at the source root | add the Dockerfile |
| `Dockerfile functions unsupported` | a Dockerfile on another function runtime | set `runtime: binary`, or remove the Dockerfile |
| `compiled function executable must be inside /app` | `ENTRYPOINT` names a path outside `/app` | copy the executable to `/app/handler` |
| `compiled function build command must be a literal executable path` | shell-form or templated `ENTRYPOINT` | use the exec form, `ENTRYPOINT ["/app/handler"]` |
| `exec format error` or `no such file or directory` on the first request | dynamically linked, or built for another architecture | link statically for Linux x86_64 |
| `handler prewarm unavailable` in the runner log, then 500s | executable contains the protocol marker but never writes the ready line | write `{"__faas_ready":true}` first when `FAAS_PERSISTENT_WORKER=1` |
| build stopped at 15 min | release build too slow for the build VM | cache dependencies in an earlier layer, reduce LTO, or build fewer crates |

## See also

- [`go124` runtime](go124.md): the shared runner and protocol
- [Functions and runtimes](../functions.md)
- [Handler API](../handler-api.md)
