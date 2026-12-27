// adr: 368 — build-time abuse signature scan.
package abusescan

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestScanBytesRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		data   string
		rule   string
		action Action
	}{
		{"xmrig release binary", "\x7fELF...XMRig 6.21.0 built with RandomX support --donate-level", "miner-xmrig", ActionBlock},
		{"stratum client", `{"method":"mining.subscribe"} ... pool: stratum+tcp://pool.example:3333`, "miner-stratum", ActionBlock},
		{"pool domain only", "const pool = 'gulf.moneroocean.stream:10128'", "miner-pool-domain", ActionFlag},
		{"masscan", "masscan 1.3.2 usage: --rate <pps> --banners", "scanner-masscan", ActionBlock},
		{"zmap", "zmap --probe-module=tcp_synscan --target-port=22", "scanner-zmap", ActionBlock},
		{"hping3", "hping3 -S --flood --rand-source", "flood-hping3", ActionBlock},
		{"proxy server", "go.buildid ... github.com/fatedier/frp/server", "proxy-server", ActionFlag},
		{"evilginx phishlet", "proxy_hosts:\n  - {phish_sub: 'login', orig_sub: 'accounts', domain: 'example.com'}\nauth_tokens:\n", "phishing-phishlet", ActionBlock},
		{"google sign-in relay", `buf.replaceAll("https://accounts.google.com", HOST); if (key === "content-security-policy") return;`, "phishing-login-relay", ActionBlock},
		{"microsoft sign-in relay", `text.replace(/login\.microsoftonline\.com/g, host); headers.delete('Content-Security-Policy')`, "phishing-login-relay", ActionBlock},
		{"minified relay", "b.replaceAll(`login.live.com`,h);r.delete(`content-security-policy`)", "phishing-login-relay", ActionBlock},
		{"injected sign-in capture", `if (el.id === "identifierNext" || el.id === "passwordNext") navigator.sendBeacon("/c", JSON.stringify([document.cookie, localStorage]))`, "phishing-login-capture", ActionBlock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ScanBytes("f", []byte(tc.data))
			found := false
			for _, f := range got {
				if f.RuleID == tc.rule {
					found = true
					if f.Action != tc.action {
						t.Fatalf("%s action = %s, want %s", tc.rule, f.Action, tc.action)
					}
				}
			}
			if !found {
				t.Fatalf("findings %+v, want rule %s", got, tc.rule)
			}
		})
	}
}

// Words that appear in ordinary code and docs must not trip a blocking rule
// on their own.
func TestScanBytesBenign(t *testing.T) {
	for _, data := range []string{
		"# Security\nWe scan for XMRig and other miners in CI.",
		"Our stratum dashboard shows your hashrate. Protocol: stratum+tcp://",
		"masscan is a port scanner; we do not ship it.",
		"import { flood } from './fill'; hping3 docs",
		// A post that explains the phishlet format.
		"An evilginx phishlet maps phish_sub to orig_sub under proxy_hosts.",
		// A server that offers Google sign-in and sets its own headers.
		`const auth = "https://accounts.google.com/o/oauth2/v2/auth"; res.setHeader("Content-Security-Policy", "frame-src https://accounts.google.com"); res.setHeader("Set-Cookie", sid)`,
		// A development proxy, and a test that points Google at a fake server.
		`createProxyMiddleware({ target: "https://api.example.com", selfHandleResponse: true }); headers["content-security-policy"]`,
		`url.replace("https://accounts.google.com", fakeGoogle.url)`,
		// A browser test that signs in to Google.
		`await page.click("#identifierNext"); await page.click("#passwordNext"); await page.evaluate(() => document.cookie + localStorage.length)`,
	} {
		if got := ScanBytes("README.md", []byte(data)); Blocking(got) {
			t.Fatalf("benign text %q blocked: %+v", data, got)
		}
	}
}

func TestScanTree(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A match straddling the first chunk boundary.
	boundary := append(bytes.Repeat([]byte("a"), chunkBytes-5), []byte("stratum+tcp://h mining.submit")...)
	write("node_modules/evil/bin/run", boundary)
	// The two halves of a rule in different chunks, the second half first.
	split := append([]byte("replaceAll('accounts.google.com', h)"), bytes.Repeat([]byte("a"), 2*chunkBytes)...)
	write("app/relay.js", append(split, []byte("content-security-policy")...))
	write("app/server.js", []byte("console.log('hello')"))
	write("assets/logo.png", []byte("xmrig randomx")) // skipped extension
	big := filepath.Join(dir, "huge.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxFileBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}

	findings, stats, err := ScanTree(context.Background(), dir)
	if err != nil {
		t.Fatalf("ScanTree: %v", err)
	}
	want := []Finding{
		{Path: "app/relay.js", RuleID: "phishing-login-relay", Category: CategoryPhishing, Action: ActionBlock},
		{Path: "node_modules/evil/bin/run", RuleID: "miner-stratum", Category: CategoryMiner, Action: ActionBlock},
	}
	if !slices.Equal(findings, want) {
		t.Fatalf("findings = %+v, want %+v", findings, want)
	}
	if !Blocking(findings) {
		t.Fatal("blocking findings must block")
	}
	if stats.Files != 3 || stats.Skipped != 2 || stats.Truncated {
		t.Fatalf("stats = %+v, want 3 scanned, 2 skipped (png, oversize), not truncated", stats)
	}
}
