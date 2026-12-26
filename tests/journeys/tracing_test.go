package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tracedDependency is a public host each traced app calls once per request.
const tracedDependency = "example.com"

// TestAutomaticTracing turns tracing on, without any tracing code, for the
// three ways a Node or Python app runs: a Node function, a Python function
// and a Node app built from its own Dockerfile. In each, the call the app
// makes must show up under the request that made it. TestDebugger's probe
// builds its own spans, so it stays green when auto-instrumentation records
// nothing (ADR-958 amendment 2026-12-24).
func TestAutomaticTracing(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "tracing")
	skipHidden(t, hidden, "production-debugger")
	const manifest = "tracing:\n  enabled: true\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		args  []string
	}{
		{"node-function", map[string]string{
			"gregale.yaml": manifest,
			"package.json": `{"name":"traced-node-function","type":"module"}`,
			"handler.js":   "export async function handler() {\n  const r = await fetch(\"https://" + tracedDependency + "/\");\n  return { upstream: r.status };\n}\n",
		}, []string{"--function", "--runtime", "node24", "--handler", "handler.handler"}},
		{"python-function", map[string]string{
			"gregale.yaml":     manifest,
			"requirements.txt": "requests\n",
			"handler.py":       "import requests\n\n\ndef handler(event, ctx):\n    return {\"upstream\": requests.get(\"https://" + tracedDependency + "/\", timeout=10).status_code}\n",
		}, []string{"--function", "--runtime", "python313", "--handler", "handler.handler"}},
		{"node-dockerfile", map[string]string{
			"gregale.yaml": manifest,
			"Dockerfile":   "FROM node:24-slim\nWORKDIR /srv\nCOPY server.js .\nEXPOSE 8080\nCMD [\"node\", \"server.js\"]\n",
			"server.js": "require(\"node:http\").createServer(async (req, res) => {\n  const r = await fetch(\"https://" + tracedDependency +
				"/\");\n  res.end(JSON.stringify({ upstream: r.status }));\n}).listen(process.env.PORT || 8080, \"0.0.0.0\");\n",
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := t.TempDir()
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			slug := tg.app(t, "traced-"+tc.name)
			receipt := tg.deploy(t, slug, append([]string{"--path", src}, tc.args...)...)
			base := strings.TrimRight(str(receipt, "app_url"), "/")
			if base == "" {
				base = tg.appURL(slug)
			}
			load(t, base+"/", 10, 2, http.StatusOK)
			j := &debuggerJourney{tg: tg, slug: slug}
			eventually(t, tracedDependency+" under the app's requests", 4*time.Minute, 15*time.Second, func() (bool, string) {
				doc := j.read(t, "debug", "dependencies", slug)
				deps, _ := field(doc, "dependencies").([]any)
				for _, d := range deps {
					if str(d, "name") == tracedDependency {
						return true, ""
					}
				}
				return false, compact(deps)
			})
		})
	}
}
