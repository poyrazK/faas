package rootfs

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The SDKs' batched wrapper (ADR-20261225210000) behind the real adapters:
// requests one worker holds at once reach the handler as one call, an error
// result fails its own request, and a cancelled request leaves the others.

const pythonBatchedHandler = `import asyncio
from gregale._function_batch import batched

@batched(max_size=3, wait_ms=5000)
async def handler(events, contexts):
    await asyncio.sleep(0.05)
    return [ValueError("bad item") if e["path"] == "/bad" else {"statusCode": 200, "body": {"size": len(events)}} for e in events]
`

const pythonBatchedSyncHandler = `from gregale._function_batch import batched

@batched(max_size=3, wait_ms=5000)
def handler(events, contexts):
    return [ValueError("bad item") if e["path"] == "/bad" else {"statusCode": 200, "body": {"size": len(events)}} for e in events]
`

const nodeBatchedHandler = `import { batched } from './function-batch.ts';
export const handler = batched(async (events) => {
  await new Promise((resolve) => setTimeout(resolve, 50));
  return events.map((e) => (e.path === '/bad' ? new Error('bad item') : { statusCode: 200, body: { size: events.length } }));
}, { maxSize: 3, waitMs: 5000 });
`

// fakeHTTPX is what the SDK's request context needs of httpx, which the test
// machine may not have.
const fakeHTTPX = `class Headers(dict):
    def __init__(self, items=()):
        super().__init__((k.lower(), v) for k, v in (items.items() if hasattr(items, "items") else items))

    def get(self, key, default=None):
        return super().get(key.lower(), default)

    def get_list(self, key):
        return [self[key.lower()]] if key.lower() in self else []

class BaseTransport: ...
class AsyncBaseTransport: ...
`

// fakeNodeFlags is the one value the SDK's request context takes from flags.ts.
const fakeNodeFlags = `export const GREGALE_FLAG_PROPAGATION_HEADER = 'X-Faas-Flag-Context';
`

func TestPythonAdapterBatchedHandler(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	for name, handler := range map[string]string{"async": pythonBatchedHandler, "sync": pythonBatchedSyncHandler} {
		t.Run(name, func(t *testing.T) {
			sdk := filepath.Join("..", "..", "sdk", "python", "gregale")
			dir := batchedFixture(t, map[string]string{
				".faas-handler.py": handler, "handler.py": pythonFunctionAdapter,
				"httpx.py": fakeHTTPX, "gregale/__init__.py": "",
				"gregale/_function_batch.py": readSDK(t, filepath.Join(sdk, "_function_batch.py")),
				"gregale/release_context.py": readSDK(t, filepath.Join(sdk, "release_context.py")),
			})
			a, _ := startSharedAdapter(t, python, filepath.Join(dir, "handler.py"), 3)
			exerciseBatchedAdapter(t, a)
		})
	}
}

func TestNodeAdapterBatchedHandler(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, _ := exec.Command(node, "-p", "process.features.typescript").Output(); strings.TrimSpace(string(out)) != "strip" {
		t.Skip("this node does not run TypeScript, and the SDK is not built here")
	}
	// The sources import each other by their built names.
	source := func(name string) string {
		text := readSDK(t, filepath.Join("..", "..", "sdk", "node", "src", name))
		return strings.NewReplacer("'./release-context.js'", "'./release-context.ts'", "'./flags.js'", "'./flags.ts'").Replace(text)
	}
	dir := batchedFixture(t, map[string]string{
		"package.json": `{"type":"module"}`, "handler.js": nodeBatchedHandler, "adapter.mjs": nodeFunctionAdapter,
		"function-batch.ts": source("function-batch.ts"), "release-context.ts": source("release-context.ts"), "flags.ts": fakeNodeFlags,
	})
	a, _ := startSharedAdapter(t, node, filepath.Join(dir, "adapter.mjs"), 3)
	exerciseBatchedAdapter(t, a)
}

func readSDK(t *testing.T, path string) string {
	t.Helper()
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(source)
}

func batchedFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func exerciseBatchedAdapter(t *testing.T, a *sharedAdapter) {
	t.Helper()
	// The batch is full at three, long before its wait ends.
	a.request("1", "/", "")
	a.request("2", "/bad", "")
	a.request("3", "/", "")
	for range 3 {
		got := a.next()
		if got.ID == "2" {
			if got.Status != 500 {
				t.Fatalf("the failed item answered %+v, want 500", got)
			}
			continue
		}
		raw, _ := base64.StdEncoding.DecodeString(got.BodyB64)
		var body struct{ Size int }
		if err := json.Unmarshal(raw, &body); err != nil || got.Status != 200 || body.Size != 3 {
			t.Fatalf("request %s answered %d %s, want a batch of 3; stderr=%s", got.ID, got.Status, raw, a.stderr)
		}
	}
}
