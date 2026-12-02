package nodetrace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The checked-in bundle is the one `make node-trace-bundle` builds from the
// lockfile, trace.js and build.mjs beside it.
func TestScriptMatchesInputs(t *testing.T) {
	h := sha256.New()
	for _, name := range []string{"package-lock.json", "trace.js", "build.mjs"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		h.Write(data)
	}
	want := "// gregale-node-trace inputs-sha256=" + hex.EncodeToString(h.Sum(nil)) + "\n"
	if !strings.HasPrefix(Script, want) {
		first, _, _ := strings.Cut(Script, "\n")
		t.Fatalf("trace.cjs was built from other inputs (%s); run make node-trace-bundle", first)
	}
}

// The build runs the bundle alone, with no node_modules of its own: a module
// it leaves outside the bundle fails every trace (ADR-20261130205742). A data
// file the app is handed (settings.env, like a .env dotenv reads) is not code
// the trace must parse. It runs only where node is installed.
func TestScriptRunsAlone(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	files := map[string]string{
		"app/package.json":                     `{"name":"t","scripts":{"start":"node server.js settings.env"},"dependencies":{"ms":"1.0.0","unused":"1.0.0"}}`,
		"app/server.js":                        `require("ms")`,
		"app/settings.env":                     "A=\"x\"\nB=y z\n",
		"app/node_modules/ms/package.json":     `{"name":"ms","version":"1.0.0"}`,
		"app/node_modules/ms/index.js":         `module.exports = 1`,
		"app/node_modules/unused/package.json": `{"name":"unused","version":"1.0.0"}`,
		"app/node_modules/unused/index.js":     `module.exports = 2`,
		"trace.cjs":                            Script,
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(app, ".gregale-node-trace.json")
	commands, _ := json.Marshal(map[string]any{"commands": []string{"npm run start"}, "out": out})
	if err := os.WriteFile(filepath.Join(dir, "commands.json"), commands, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, filepath.Join(dir, "trace.cjs"), filepath.Join(dir, "commands.json"))
	cmd.Dir = app
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("trace: %v\n%s", err, log)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read list: %v", err)
	}
	var list struct {
		Keep []string `json:"keep"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(list.Keep, "node_modules/ms/index.js") || slices.Contains(list.Keep, "node_modules/unused/index.js") {
		t.Fatalf("keep = %v, want ms and not unused", list.Keep)
	}
}
