package journeys

// adr: 20261206150000 — a seller declares a required per-customer
// credential; the customer's call is refused before the app wakes with MCP
// URL elicitation (-32042) naming the hosted page; the customer sets the
// value there; the next call reaches the app with Gregale-Credential-*.
// These steps run inside TestMCPSeller, after its plan checks, because a
// required credential refuses every tool call until it is set.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const mcpCredentialField = "github_token"

// instrumentCredentialProbe patches the generated Node server so the add
// tool reports a hash of the Gregale-Credential-Github-Token header its
// request carried, and the compute node that served it. The value itself
// never leaves the app.
func (j *mcpSellerJourney) instrumentCredentialProbe(t *testing.T) {
	t.Helper()
	server := filepath.Join(j.source, "server.js")
	src, err := os.ReadFile(server)
	if err != nil {
		t.Fatal(err)
	}
	const listen = "const listener = app.listen("
	if !strings.Contains(string(src), listen) {
		t.Fatalf("server.js has no %q to wrap; update the journey's probe for the new starter", listen)
	}
	patched := "import { createServer as journeyServer } from 'node:http';\nimport { createHash as journeyHash } from 'node:crypto';\n" +
		strings.Replace(string(src), listen, `const listener = journeyServer((req, res) => {
  const v = req.headers['gregale-credential-github-token'];
  globalThis.journeyCredential = v ? journeyHash('sha256').update(String(v)).digest('hex').slice(0, 16) : 'none';
  globalThis.journeyNode = req.headers['x-faas-node-id'] || 'unknown';
  app(req, res);
}).listen(`, 1)
	writeFile(t, j.source, "server.js", patched)

	const addText = "content: [{ type: 'text', text: String(sum) }]"
	found := false
	walkErr := filepath.WalkDir(j.source, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".js") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(b), addText) {
			return nil
		}
		found = true
		out := strings.Replace(string(b), addText,
			"content: [{ type: 'text', text: String(sum) + ' credential=' + (globalThis.journeyCredential || 'none') + ' node=' + (globalThis.journeyNode || 'unknown') + ';' }]", 1)
		return os.WriteFile(path, []byte(out), 0o644)
	})
	if walkErr != nil {
		t.Fatalf("patch generated server: %v", walkErr)
	}
	if !found {
		t.Fatalf("no add tool text %q in the generated server; update the journey's probe for the new starter", addText)
	}
}

func credentialDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:16]
}

// credentialDeclared: the seller asks every customer for a GitHub token.
// Skips (and the steps after it) where the capability is not released.
func (j *mcpSellerJourney) credentialDeclared(t *testing.T) {
	res := j.cli(t, time.Minute, "mcp", "server", "credentials", "declare", "--app", j.app, mcpCredentialField,
		"--label", "GitHub token", "--help-url", "https://github.com/settings/tokens")
	switch {
	case res.exit == 0:
		j.credentialDeclaredOK = true
	case res.problemCode() == "capability_not_released":
		t.Skip("consumer credentials are not released to this account (platform flag mcp_consumer_credentials)")
	default:
		t.Fatalf("credentials declare: exit %d: %s", res.exit, res.problem())
	}
}

// credentialRequiredElicits: without the value, a tool call is answered by
// the gateway with -32042 and the customer's own credentials page.
func (j *mcpSellerJourney) credentialRequiredElicits(t *testing.T) {
	if !j.credentialDeclaredOK {
		t.Skip("no credential declared")
	}
	deadline := time.Now().Add(90 * time.Second) // the gateway caches an app's fields for a minute
	for {
		r := j.session.post(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "tools/call",
			"params": map[string]any{"name": "add", "arguments": map[string]any{"a": 1, "b": 2}}})
		if r.err != nil || r.status != http.StatusOK {
			t.Fatalf("add without the credential = %s", r)
		}
		if r.header.Get("X-Faas-Error-Code") == "consumer_credential_required" {
			var answer struct {
				Error struct {
					Code int `json:"code"`
					Data struct {
						SetupURL     string              `json:"setup_url"`
						Elicitations []map[string]string `json:"elicitations"`
					} `json:"data"`
				} `json:"error"`
			}
			if err := json.Unmarshal(r.body, &answer); err != nil || answer.Error.Code != -32042 || answer.Error.Data.SetupURL == "" ||
				len(answer.Error.Data.Elicitations) != 1 || answer.Error.Data.Elicitations[0]["url"] != answer.Error.Data.SetupURL {
				t.Fatalf("refusal is not URL elicitation with the page: %s", r)
			}
			j.credentialURL = answer.Error.Data.SetupURL
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("add was served without the required credential: %s", r)
		}
		time.Sleep(5 * time.Second)
	}
}

// credentialSetOnPage: the customer enters the value on the hosted page,
// as its script does, with the page's link token.
func (j *mcpSellerJourney) credentialSetOnPage(t *testing.T) {
	if j.credentialURL == "" {
		t.Skip("no credentials page")
	}
	page, err := url.Parse(j.credentialURL)
	if err != nil || page.Query().Get("token") == "" {
		t.Fatalf("credentials page URL %q carries no token", j.credentialURL)
	}
	if r := get(j.credentialURL); r.err != nil || r.status != http.StatusOK || !strings.HasPrefix(r.header.Get("Content-Type"), "text/html") {
		t.Fatalf("credentials page = %s", r)
	}
	j.credentialValue = "ghp_e2e" + j.tg.runID
	body, _ := json.Marshal(map[string]string{"token": page.Query().Get("token"), "value": j.credentialValue})
	base := page.Scheme + "://" + page.Host + page.Path
	r := send(http.MethodPut, base+"/"+mcpCredentialField, map[string]string{"Content-Type": "application/json"}, body)
	if r.err != nil || r.status != http.StatusNoContent {
		t.Fatalf("set the credential on the page = %s", r)
	}
	state := get(base + "/state?token=" + url.QueryEscape(page.Query().Get("token")))
	if state.err != nil || state.status != http.StatusOK || strings.Contains(string(state.body), j.credentialValue) ||
		!strings.Contains(string(state.body), `"set":true`) {
		t.Fatalf("page state after the set (must say set, never the value) = %s", state)
	}
}

// toolSeesCredential: the next call reaches the app, which got the value
// in Gregale-Credential-github-token (it reports only a hash).
func (j *mcpSellerJourney) toolSeesCredential(t *testing.T) {
	if j.credentialValue == "" {
		t.Skip("no credential set")
	}
	out := j.session.callTool(t, "add", map[string]any{"a": 1, "b": 2})
	if want := "credential=" + credentialDigest(j.credentialValue); !strings.Contains(out, want) {
		t.Fatalf("add = %q, want the app to report %s", out, want)
	}
	if strings.Contains(out, j.credentialValue) {
		t.Fatal("the probe leaked the value")
	}
}

// credentialSeenOffOwner: the app gets the value on every node it runs on. Only
// the app's owner node may open its secrets by itself; a peer needs the owner's
// grant, and on 2026-12-22 production answered 503 there while
// tool_sees_credential passed on the owner. A floor of two instances spreads
// over nodes, so calls served by two nodes include one that is not the owner.
func (j *mcpSellerJourney) credentialSeenOffOwner(t *testing.T) {
	if j.credentialValue == "" {
		t.Skip("no credential set")
	}
	j.tg.ok(t, time.Minute, "app", j.app, "--max-concurrency", "2", "--min", "2")
	t.Cleanup(func() { j.tg.run(t, time.Minute, "app", j.app, "--min", "0", "--max-concurrency", "1") })
	eventually(t, "two instances under min 2", 3*time.Minute, 5*time.Second, func() (bool, string) {
		n := liveInstances(t, j.tg, j.app)
		return n >= 2, fmt.Sprintf("%d live instance(s)", n)
	})
	want := "credential=" + credentialDigest(j.credentialValue)
	nodes := map[string]int{}
	// Pairs of concurrent calls, so the second instance gets traffic too; 40
	// calls stay well inside the plan's 120 a minute.
	for round := 0; round < 20 && len(nodes) < 2; round++ {
		results := make([]httpResult, 2)
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i] = j.session.post(map[string]any{"jsonrpc": "2.0", "id": 1000 + 2*round + i, "method": "tools/call",
					"params": map[string]any{"name": "add", "arguments": map[string]any{"a": 1, "b": 2}}})
			}()
		}
		wg.Wait()
		for _, r := range results {
			if r.err != nil || r.status != http.StatusOK || !strings.Contains(string(r.body), want) {
				t.Fatalf("add with two instances (nodes answering so far: %v) = %s, want the app to report %s", nodes, r, want)
			}
			_, rest, _ := strings.Cut(string(r.body), " node=")
			node, _, _ := strings.Cut(rest, ";")
			if node == "" || node == "unknown" {
				t.Fatalf("the app was not told its node: %s", r)
			}
			nodes[node]++
		}
		time.Sleep(time.Second)
	}
	if len(nodes) < 2 {
		t.Skipf("every call was served by one node (%v), so the case was not reached", nodes)
	}
	t.Logf("credential seen on %d nodes: %v", len(nodes), nodes)
}

// credentialRemoved: removing the field deletes the customer's value, and
// calls are served without it again.
func (j *mcpSellerJourney) credentialRemoved(t *testing.T) {
	if !j.credentialDeclaredOK {
		t.Skip("no credential declared")
	}
	j.cliOK(t, time.Minute, "mcp", "server", "credentials", "remove", "--app", j.app, mcpCredentialField)
}
