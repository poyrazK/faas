// adr: 958
package fnadapter

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const traceRequest = `{"__faas_id":"1","method":"GET","path":"/orders","headers":{"Traceparent":"00-abc"},"query":"","body_b64":""}` + "\n"

// A function's requests arrive over stdin, where no instrumentation sees them.
// The adapters run each one inside the hook the tracing bootstrap registers,
// so the handler's own spans join the request's trace.
func TestAdaptersServeRequestsInsideTheTraceHook(t *testing.T) {
	nodeHook := `globalThis[Symbol.for("gregale.tracing.functionRequest.v1")] = async (request, run) => {
  console.error("open", request.method, request.path, request.headers.Traceparent);
  try { return await run(); } finally { console.error("close"); }
};
`
	pythonHook := `import contextlib, sys, types
@contextlib.contextmanager
def request_span(headers, method, path):
    print("open", method, path, headers["Traceparent"], file=sys.stderr, flush=True)
    try:
        yield
    finally:
        print("close", file=sys.stderr, flush=True)
module = types.ModuleType("_gregale_function_tracing")
module.request_span = request_span
sys.modules[module.__name__] = module
`
	node := map[string]string{"adapter.js": Node, "package.json": `{"type":"module"}`,
		"handler.js": nodeHook + "export async function handler() { console.error(\"handled\"); return \"ok\"; }\n"}
	python := func(def string) map[string]string {
		return map[string]string{"adapter.py": Python, ".faas-handler.py": pythonHook + def + " handler(event, ctx):\n    print(\"handled\")\n    return \"ok\"\n"}
	}
	for _, tc := range []struct {
		name, bin, adapter, concurrency string
		files                           map[string]string
	}{
		{"node", "node", "adapter.js", "1", node},
		{"node shared worker", "node", "adapter.js", "4", node},
		{"python sync", "python3", "adapter.py", "1", python("def")},
		{"python async", "python3", "adapter.py", "1", python("async def")},
		{"python sync shared worker", "python3", "adapter.py", "4", python("def")},
		{"python async shared worker", "python3", "adapter.py", "4", python("async def")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bin, err := exec.LookPath(tc.bin)
			if err != nil {
				t.Skipf("%s is not installed", tc.bin)
			}
			dir := t.TempDir()
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, filepath.Join(dir, tc.adapter))
			cmd.Env = append(os.Environ(), "FAAS_PERSISTENT_WORKER=1", "FAAS_FUNCTION_CONCURRENCY="+tc.concurrency)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if _, err := stdin.Write([]byte(traceRequest)); err != nil {
				t.Fatal(err)
			}
			// The ready line, then the response; stdin stays open until then
			// because a shared worker stops at end of input.
			reply := readLines(t, stdout, 2)
			_ = stdin.Close()
			_ = cmd.Wait()
			if !strings.Contains(reply[1], `"status":200`) && !strings.Contains(reply[1], `"status": 200`) {
				t.Fatalf("response = %s\nstderr:\n%s", reply[1], stderr.String())
			}
			if got, want := strings.TrimSpace(stderr.String()), "open GET /orders 00-abc\nhandled\nclose"; got != want {
				t.Fatalf("stderr = %q, want %q", got, want)
			}
		})
	}
}

func readLines(t *testing.T, r io.Reader, n int) []string {
	t.Helper()
	lines, scanner := []string{}, bufio.NewScanner(r)
	for len(lines) < n && scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if len(lines) < n {
		t.Fatalf("adapter wrote %d lines, want %d", len(lines), n)
	}
	return lines
}
