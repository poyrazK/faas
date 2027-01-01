package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Package rules (ADR-20270101150000): in a sandbox with rules each package
// manager trusts the gateway's certificate and installs an allowed package,
// and is refused a denied one from the index and from a lockfile. The rules
// are the session's own, so the account's policy is left alone.
func TestSandboxPackageRules(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxpackages")}
	j.key = tg.scopedKey(t, "sbx-packages", "sandboxes:write")
	s := newStory(t)
	s.check("package_managers_follow_the_rules", j.packageRules)
}

// packageManagerSetup installs the package managers the preset lacks, through
// the rules themselves.
const packageManagerSetup = `set -e
mkdir -p ~/pm && cd ~/pm
npm install --no-audit --no-fund --prefix ~/pm pnpm@9 yarn@1 bun@1 >/dev/null
python3 -m venv ~/pm/py
~/pm/py/bin/pip install -q uv poetry`

// skipPackageRulesOff skips while the control plane has the switch off; a
// session without a network is refused either way, so nothing starts.
func (j *sandboxJourney) skipPackageRulesOff(t *testing.T) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "codex", "network": map[string]any{"mode": "none"},
		"packages": map[string]any{"malware": "block"}}, j.key)
	if problemCode(res.body) == "sandbox_unsupported" {
		t.Skip("package rules are not on for this control plane yet")
	}
}

func (j *sandboxJourney) packageRules(t *testing.T) {
	get := j.tg.run(t, time.Minute, "sandbox", "package", "policy", "get", "--json")
	if get.exit != 0 || object(t, get.stdout)["effective"] == nil {
		t.Fatalf("package policy get: exit %d: %s", get.exit, j.tg.redact(tail(string(get.stderr), 500)))
	}
	j.skipPackageRulesOff(t)
	id := j.createSession(t, map[string]any{"network": map[string]any{"mode": "web"},
		"packages": map[string]any{"malware": "block", "min_age_days": 30, "deny": []string{"npm:left-pad", "pypi:six"}}})
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)
	if out := j.run(t, id, token, "user", packageManagerSetup); out.ExitCode != 0 {
		t.Fatalf("the package managers did not install under the rules: %s", tail(out.Stderr, 1500))
	}
	const bin = `export PATH="$HOME/pm/node_modules/.bin:$HOME/pm/py/bin:$PATH"; `
	node := func(install string) string {
		return bin + `d=$(mktemp -d) && cd "$d" && echo '{"name":"t","version":"1.0.0","private":true}' > package.json && ` + install
	}
	python := func(install string) string {
		return bin + `d=$(mktemp -d) && cd "$d" && python3 -m venv v && ` + install
	}
	for name, c := range map[string]struct{ cmd, allowed, denied string }{
		"npm":    {node("npm install --no-audit --no-fund PKG"), "is-number", "left-pad"},
		"pnpm":   {node("pnpm add PKG"), "is-number", "left-pad"},
		"yarn":   {node("yarn add PKG"), "is-number", "left-pad"},
		"bun":    {node("bun add PKG"), "is-number", "left-pad"},
		"pip":    {python("v/bin/pip install --no-cache-dir PKG"), "idna", "six"},
		"uv":     {python("uv pip install --no-cache --python v/bin/python PKG"), "idna", "six"},
		"poetry": {python(`printf '[project]\nname = "t"\nversion = "1.0.0"\nrequires-python = ">=3.10"\n[tool.poetry]\npackage-mode = false\n' > pyproject.toml && poetry add --no-interaction PKG`), "idna", "six"},
	} {
		if out := j.run(t, id, token, "user", strings.ReplaceAll(c.cmd, "PKG", c.allowed)); out.ExitCode != 0 {
			t.Errorf("%s cannot install %s: %s", name, c.allowed, tail(out.Stdout+out.Stderr, 800))
			continue
		}
		if out := j.run(t, id, token, "user", strings.ReplaceAll(c.cmd, "PKG", c.denied)); out.ExitCode == 0 {
			t.Errorf("%s installed %s, which the rules deny", name, c.denied)
		}
	}
	// A lockfile install asks for the file only.
	for name, cmd := range map[string]string{
		"npm ci": node(`echo '{"name":"t","version":"1.0.0","private":true,"dependencies":{"left-pad":"1.3.0"}}' > package.json && ` +
			`echo '{"name":"t","version":"1.0.0","lockfileVersion":3,"packages":{"":{"name":"t","version":"1.0.0","dependencies":{"left-pad":"1.3.0"}},` +
			`"node_modules/left-pad":{"version":"1.3.0","resolved":"https://registry.npmjs.org/left-pad/-/left-pad-1.3.0.tgz"}}}' > package-lock.json && npm ci --no-audit --no-fund`),
		"curl": "curl -fsS --max-time 20 -o /dev/null https://registry.npmjs.org/left-pad/-/left-pad-1.3.0.tgz",
	} {
		out := j.run(t, id, token, "user", cmd)
		if out.ExitCode == 0 || !strings.Contains(out.Stdout+out.Stderr, "403") {
			t.Errorf("%s of a denied version: exit %d, want a 403: %s", name, out.ExitCode, tail(out.Stdout+out.Stderr, 800))
		}
	}
	// Publishing, auditing and hosts outside the registries are not touched.
	eventually(t, "another host answers", 30*time.Second, 2*time.Second, func() (bool, string) {
		out := j.run(t, id, token, "user", "curl -fsS -o /dev/null --max-time 15 https://example.com/")
		return out.ExitCode == 0, tail(out.Stderr, 200)
	})
}
