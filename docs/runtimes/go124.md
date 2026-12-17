# `go124` runtime

Go for functions and apps. A function is a Go `main` package that Gregale
compiles and runs behind its own HTTP runner; an app is a Go program that
runs its own HTTP server. Gregale detects Go from `go.mod`. The runtime name
is historical: it names the base image line, not the compiler (see
[Go toolchain](#go-toolchain)).

Two runtime ids exist: `go124` (the default, on a glibc base) and
`go124-alpine` (opt-in, on a musl base; see [Alpine variant](#alpine-variant)).

## Go toolchain

- **Functions** (`go124`, `go124-alpine`) compile with Go 1.26.12, Gregale's
  patched release, whatever the `go` line in `go.mod` says. Go keeps the
  language semantics and `GODEBUG` defaults of that `go` line, so an older
  module builds unchanged.
- **Apps** compile with the Go release named by the `go` line in
  `go.mod`. The `gregale` Go starters write `go 1.26.12`. A line naming a
  release that no longer gets security fixes, such as `go 1.24`, builds
  with that release's last patch (Go 1.24.13), and the deployment scan
  reports its standard-library CVEs.

Older functions were built with Go 1.24.13. A deployed binary keeps the
compiler it was built with, so rebuild to move an existing app or function
onto the patched release:

1. App only: raise the `go` line, for example `go mod edit -go=1.26.12`,
   and build locally to confirm your dependencies accept it. Functions
   need no source change.
2. Redeploy from the same source with `gregale deploy`.
3. Check the new deployment's scan with
   `gregale deployment <id> --show-scan`: Go standard-library findings
   should be gone.

## Function contract

A function is a Go package with `go.mod` and a `main`. There is no HTTP
server in your code: the runner inside the microVM is the HTTP server, and
it passes each request to your compiled program over stdin and stdout, one
JSON request envelope per line in and one response envelope per line out.

Deploy a function from a directory with `handler.go` at its root:

```bash
gregale deploy --function --runtime go124
```

or start from the template:

```bash
gregale init --template function-go --path ./hello-go
cd hello-go && gregale deploy
```

Programs that speak the persistent protocol (below) are started once and
reused; any other program runs once per request.

### Persistent handlers

A persistent handler stays alive between requests, so whatever `main`
sets up before serving (clients, pools, caches) is paid once per instance
instead of once per request. The runner starts it before the instance is
ready, which also fails a broken handler at deploy time. Up to four
handler processes serve concurrent requests.

When an instance is restored from a snapshot, the runner replaces its
handler processes before the instance serves traffic. A process resumed
from a snapshot would carry the random-number state it held at capture,
shared with every other instance restored from the same snapshot. Node and
Python handlers reseed in place; a compiled handler has no reseed hook, so
it is restarted instead. A Go process starts in milliseconds, and the new
one starts in the background while the instance resumes.

The simplest way to write one is `function.Serve` from the
[Go SDK](../sdks.md), which runs a standard `net/http` handler
(`http.ServeMux`, chi, gin, …):

```bash
go get github.com/gregale-dev/gregale-go@latest
```

```go
package main

import (
	"fmt"
	"net/http"

	"github.com/gregale-dev/gregale-go/function"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hello/{name}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "hello, %s\n", r.PathValue("name"))
	})
	function.Serve(mux)
}
```

Inside the runner, `function` redirects ordinary stdout writes
(`fmt.Println`, loggers built on `os.Stdout`) to stderr, which reaches
`gregale logs`. A panic answers that request with the `handler_error`
500 and the process keeps serving. Every value of a response header is
sent, several `Set-Cookie` headers included; a repeated request header
arrives as one value joined with `", "` (`"; "` for `Cookie`).

### Streaming

A handler that calls `Flush` (through `http.Flusher` or
`http.ResponseController`) streams its response. The status and headers go
out at the first `Flush`, and each later `Flush` sends what was written
since, so server-sent events and long outputs reach the client as they are
produced:

```go
mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	for i := range 3 {
		fmt.Fprintf(w, "data: tick %d\n\n", i)
		_ = rc.Flush()
		time.Sleep(time.Second)
	}
})
```

A panic after the first `Flush` aborts the response; the client sees a
truncated body.
The whole invocation, the stream included, may run for the longer of the
app's request timeout and 30 s (`gregale app APP --request-timeout SECONDS`,
up to 1 min on Hobby, 5 min on Pro and 15 min on Scale), and the gateway
carries it to the client on Hobby, Pro and Scale (Free buffers it).

### The protocol without the SDK

For handlers that do not use the SDK (the `function-go` template implements
it with the standard library only):

1. The binary contains the bytes `FAAS_PERSISTENT_PROTOCOL_V1`, for
   example in a constant the program uses. The runner scans the binary
   for them once at startup.
2. When `FAAS_PERSISTENT_WORKER=1`, the handler writes
   `{"__faas_ready":true}` as its first stdout line once it is ready.
3. It then reads one request envelope per stdin line and writes one
   response envelope per stdout line, until stdin closes.
4. To stream, it writes instead `{"frame":"head","status":200,"headers":{…}}`,
   then `{"frame":"chunk","body_b64":"…"}` lines, then `{"frame":"end"}`,
   or `{"frame":"error","message":"…"}` to abort. Any header value may be
   a list of strings, one header line each.

A handler that loops until stdin closes also works under the
per-request path, which sends one envelope and closes stdin.

Gregale runs your compiled program as `/app/handler`, and sets
`FAAS_RUNTIME=go124` in its environment so your code can branch on the
runtime.

### Minimal per-request handler

```go
package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
)

type request struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Query   string            `json:"query"`
	BodyB64 string            `json:"body_b64"`
}

type response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	BodyB64 string            `json:"body_b64"`
}

func main() {
	raw, _ := io.ReadAll(os.Stdin)
	var req request
	_ = json.Unmarshal(raw, &req)

	body, _ := json.Marshal(map[string]string{"hello": "world"})

	_ = json.NewEncoder(os.Stdout).Encode(response{
		Status:  200,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(body),
	})
}
```

### Local smoke test

The envelope round-trips with a shell pipe, because the runner only
translates HTTP to JSON on stdin and stdout:

```
echo '{"method":"GET","path":"/hello","headers":{},"query":"","body_b64":""}' \
  | go run main.go
```

prints a JSON response envelope on stdout. Production runs the same
binary.

### CGO

Builds default to `CGO_ENABLED=0`, so the standard case needs nothing.
If you need CGO (SQLite bindings, for example), your binary must link
against the libc of the runtime's base:

- `runtime: go124` (default): a glibc base (Wolfi), compatible with
  binaries built on Debian Bookworm.
- `runtime: go124-alpine` (opt-in): a musl base. See
  [Alpine variant](#alpine-variant).

## App contract

An app has the same `go.mod` and `main` shape, but `main` runs its own HTTP
server on the port in `PORT`. Gregale builds a static binary and starts it;
no other wiring is needed.

## Base image

Go functions and apps run on a shared runtime base that keeps the C
libraries a Go binary may need but not the Go compiler. The base is shared
by every `go124` app, so only your binary (typically 5–30 MB) counts toward
your plan's app layer limit (see [Plans and pricing](../plans.md)).

## Alpine variant

Set `runtime: go124-alpine` on the function or app to run on a musl base
instead of the default glibc one. It is smaller, and `CGO_ENABLED=0`
binaries (the default) run on either base unchanged.

With CGO bindings (for example `mattn/go-sqlite3`), link them against musl:
build in your Dockerfile with `FROM golang:1.24-alpine AS build`. A glibc
binary on the musl base fails with `exec format error` on its first wake.

## Detection

Gregale checks a project for a Dockerfile first, then Node, Python and Go.
A project with both a `Dockerfile` and a `go.mod` builds from the
Dockerfile. A project with both `go.mod` and `requirements.txt` builds as a
Python app; remove `requirements.txt` to build it as Go.

## Failure modes

| Symptom | Cause | Fix |
|---|---|---|
| `unknown archive shape` | no `go.mod`, `package.json`, `requirements.txt`, or `Dockerfile` | add `go.mod` |
| `railpack: plan "go" failed` | compiler or build-plan failure | read the build log and fix the reported error |
| handler exec fails with `exec format error` | CGO binary built against another libc than the base | rebuild against the matching libc (glibc for `go124`, musl for `go124-alpine`) |
| `exec format error` on first wake, alpine runtime | cgo binary links glibc, the musl base rejects it | build with `FROM golang:1.24-alpine AS build` in your Dockerfile |
| `handler prewarm unavailable` in the runner log, then 500s | binary contains the protocol marker but does not write the ready line | write `{"__faas_ready":true}` first when `FAAS_PERSISTENT_WORKER=1`, or use `function.Serve` |

## See also

- [Handler API](../handler-api.md)
- [Functions and runtimes](../functions.md)
- [`binary` runtime](binary.md): any compiled language, built from your Dockerfile
- [Request tracing](../tracing.md#go): spans from Go apps and functions
- [Builds and framework detection](../build.md)
