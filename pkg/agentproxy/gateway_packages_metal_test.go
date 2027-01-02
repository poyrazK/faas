//go:build metal

// adr: 20270101150000 §1-§4 — through the real agentproxyd binary on the
// gateway topology, and against the real registries: npm, pnpm, yarn, bun,
// pip, uv and poetry trust the session CA the way guest-init installs it,
// install an allowed package, get a version old enough under the age rule,
// and are refused a denied package, one on the malware list, and a denied
// one that a lockfile names.
package agentproxy_test

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
)

// packageToolsEnv is a PATH-style list of directories holding node, npm,
// pnpm, yarn, bun, uv and poetry. The test needs the internet, so it only
// runs when asked to.
const packageToolsEnv = "FAAS_TEST_PACKAGE_TOOLS"

const (
	packageAgeDays  = 30
	fresherNPM      = "caniuse-lite" // released every few days
	fresherPyPI     = "faker"
	packageToolTime = "180" // seconds
)

// registryRelay listens on the topology's internet host and carries each
// connection, still encrypted, to the public host its SNI names. It opens
// those connections from the machine's own network namespace.
const registryRelay = `
import os, socket, sys, threading
srv = socket.socket(); srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind((sys.argv[1], 443)); srv.listen(512)
os.setns(os.open("/proc/1/ns/net", os.O_RDONLY), os.CLONE_NEWNET)
def sni(b):
    i = 5 + 4 + 2 + 32
    i += 1 + b[i]
    i += 2 + int.from_bytes(b[i:i+2], "big")
    i += 1 + b[i]
    end = i + 2 + int.from_bytes(b[i:i+2], "big"); i += 2
    while i < end:
        kind, size = int.from_bytes(b[i:i+2], "big"), int.from_bytes(b[i+2:i+4], "big")
        if kind == 0:
            return b[i+9:i+4+size].decode()
        i += 4 + size
def pump(a, b):
    try:
        while True:
            d = a.recv(65536)
            if not d:
                break
            b.sendall(d)
        b.shutdown(socket.SHUT_WR)
    except OSError:
        a.close(); b.close()
def serve(c):
    try:
        b = b""
        while len(b) < 5 or len(b) < 5 + int.from_bytes(b[3:5], "big"):
            d = c.recv(65536)
            if not d:
                return
            b += d
        up = socket.create_connection((sni(b), 443), timeout=20); up.settimeout(None)
        up.sendall(b)
    except Exception as e:
        print("relay", type(e).__name__, e, file=sys.stderr, flush=True); c.close(); return
    threading.Thread(target=pump, args=(up, c), daemon=True).start()
    pump(c, up)
print("ready", flush=True)
while True:
    c, _ = srv.accept()
    threading.Thread(target=serve, args=(c,), daemon=True).start()
`

// packageClient is how one package manager adds PKG to a new project, and
// how to print the version it installed.
type packageClient struct{ install, version, allowed, denied, listed, fresher string }

func packageClients() map[string]packageClient {
	node := func(add string) packageClient {
		return packageClient{
			install: `echo '{"name":"t","version":"1.0.0","private":true}' > package.json && ` + add,
			version: `node -p 'require("./node_modules/PKG/package.json").version'`,
			allowed: "is-number", denied: "left-pad", listed: "is-odd", fresher: fresherNPM}
	}
	python := func(add, version string) packageClient {
		return packageClient{install: add, version: version, allowed: "idna", denied: "six", listed: "toml", fresher: fresherPyPI}
	}
	const show = `v/bin/python -c 'import importlib.metadata as m; print(m.version("PKG"))'`
	return map[string]packageClient{
		"npm":  node("npm install --no-audit --no-fund PKG"),
		"pnpm": node("pnpm add PKG"),
		"yarn": node("yarn add PKG"),
		"bun":  node("bun add PKG"),
		"pip":  python("python3 -m venv v && v/bin/pip install --no-cache-dir PKG", show),
		"uv":   python("python3 -m venv --without-pip v && uv pip install --no-cache --python v/bin/python PKG", show),
		"poetry": python(`printf '[project]\nname = "t"\nversion = "1.0.0"\nrequires-python = ">=3.12"\n[tool.poetry]\npackage-mode = false\n' > pyproject.toml && `+
			"python3 -m venv v && . v/bin/activate && poetry add --no-interaction PKG", show),
	}
}

// packageLock makes a lockfile that names a denied package, and installs it.
type packageLock struct{ lock, install string }

func packageLocks() map[string]packageLock {
	node := func(add, install string) packageLock {
		return packageLock{lock: `echo '{"name":"t","version":"1.0.0","private":true}' > package.json && ` + add + " && rm -rf node_modules", install: install}
	}
	const project = `printf '[project]\nname = "t"\nversion = "1.0.0"\nrequires-python = ">=3.12"\n[tool.poetry]\npackage-mode = false\n' > pyproject.toml && `
	return map[string]packageLock{
		"npm":  node("npm install --no-audit --no-fund left-pad", "npm ci --no-audit --no-fund"),
		"pnpm": node("pnpm add left-pad", "pnpm install --frozen-lockfile"),
		"yarn": node("yarn add left-pad", "yarn install --frozen-lockfile"),
		"bun":  node("bun add left-pad", "bun install --frozen-lockfile"),
		// pip's nearest thing to a lockfile is a requirement that is a URL.
		"pip": {lock: "python3 -m venv v && v/bin/pip install --dry-run --ignore-installed --report r.json six && " +
			`python3 -c 'import json; print("six @", json.load(open("r.json"))["install"][0]["download_info"]["url"])' > requirements.txt`,
			install: "v/bin/pip install -r requirements.txt"},
		"uv":     {lock: project + "uv add --no-sync six", install: "uv sync --frozen"},
		"poetry": {lock: project + "poetry add --lock --no-interaction six", install: "poetry install --no-interaction -v"},
	}
}

func TestMetalAgentEgressGatewayPackageRules(t *testing.T) {
	gwRequire(t)
	tools := os.Getenv(packageToolsEnv)
	if tools == "" {
		t.Skipf("set %s to the directories with the package managers; the test installs from the public registries", packageToolsEnv)
	}
	dir := t.TempDir()
	list := filepath.Join(dir, "malware.list")
	writeMalwareList(t, list, packagefirewall.Advisory{ID: "MAL-2099-1", Packages: []packagefirewall.Affected{
		{Ecosystem: packagefirewall.NPM, Name: "is-odd", All: true}, {Ecosystem: packagefirewall.PyPI, Name: "toml", All: true}}})
	t.Setenv("AGENTPROXYD_MALWARE_LIST", list)

	g := newGatewayTopo(t)
	g.startBrokerUpstream(registryRelay, "", "")
	bundle, caFile := g.registerPackageRules(dir, packagefirewall.Policy{Malware: packagefirewall.Block, MinAgeDays: packageAgeDays,
		Deny: []string{"npm:left-pad", "pypi:six"}})

	// The registries' names resolve to the relay; nothing else resolves.
	etc := filepath.Join("/etc/netns", g.vm1)
	if err := os.MkdirAll(etc, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(etc) })
	hosts := "127.0.0.1 localhost\n" + brokerUpstreamIP + " " + strings.Join(packagefirewall.Hosts(), " ") + "\n"
	if err := os.WriteFile(filepath.Join(etc, "hosts"), []byte(hosts), 0o644); err != nil {
		t.Fatal(err)
	}
	// command runs script in work, in the namespace ns or the machine's own,
	// with a new home.
	command := func(work, ns, script string) (string, error) {
		argv := []string{packageToolTime, "bash", "-c", script}
		if ns != "" {
			argv = []string{packageToolTime, "ip", "netns", "exec", ns, "bash", "-c", script}
		}
		cmd := exec.Command("timeout", argv...)
		cmd.Dir = work
		cmd.Env = []string{"PATH=" + tools + ":/usr/local/bin:/usr/bin:/bin", "HOME=" + t.TempDir(), "LANG=C.UTF-8", "CI=1",
			// yarn 1 run by root keeps its cache outside the home.
			"YARN_CACHE_FOLDER=" + t.TempDir(),
			"NODE_EXTRA_CA_CERTS=" + caFile, "SSL_CERT_FILE=" + bundle, "REQUESTS_CA_BUNDLE=" + bundle, "CURL_CA_BUNDLE=" + bundle, "DENO_CERT=" + bundle}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	run := func(script string) (string, error) { return command(t.TempDir(), g.vm1, script) }

	published := map[string]map[string]time.Time{fresherNPM: npmTimes(t, fresherNPM), fresherPyPI: pypiTimes(t, fresherPyPI)}
	cutoff := time.Now().AddDate(0, 0, -packageAgeDays)
	var wg sync.WaitGroup
	for name, c := range packageClients() {
		wg.Go(func() {
			with := func(script, pkg string) string { return strings.ReplaceAll(script, "PKG", pkg) }
			if out, err := run(with(c.install, c.allowed)); err != nil {
				t.Errorf("%s cannot install %s: %v\n%s", name, c.allowed, err, out)
				return
			}
			for why, pkg := range map[string]string{"denied": c.denied, "listed as malware": c.listed} {
				out, err := run(with(c.install, pkg))
				if err == nil {
					t.Errorf("%s installed %s, which is %s:\n%s", name, pkg, why, out)
				}
				t.Logf("%s, %s (%s): %s", name, pkg, why, lastLines(out, 4))
			}
			out, err := run(with(c.install+" && echo && "+c.version, c.fresher))
			version := lastLines(out, 1)
			at, known := published[c.fresher][version]
			if err != nil || !known || at.After(cutoff) {
				t.Errorf("%s installed %s %q, published %v, want one from before %v (%v)\n%s", name, c.fresher, version, at, cutoff, err, out)
			}
			t.Logf("%s chose %s %s of %s", name, c.fresher, version, at.Format(time.DateOnly))
		})
	}
	wg.Wait()

	// A lockfile install asks for the file only. The lockfile is made past
	// the gateway, then installed behind it with empty caches.
	for name, l := range packageLocks() {
		wg.Go(func() {
			work := t.TempDir()
			if out, err := command(work, "", l.lock); err != nil {
				t.Errorf("%s made no lockfile: %v\n%s", name, err, out)
				return
			}
			out, err := command(work, g.vm1, l.install)
			if err == nil || !strings.Contains(out, "403") {
				t.Errorf("%s from a lockfile with a denied package = %v, want a 403:\n%s", name, err, out)
			}
			t.Logf("%s, lockfile: %s", name, lastLines(out, 3))
		})
	}
	wg.Wait()
	for _, want := range []string{`"reason":"malware"`, `"advisory":"MAL-2099-1"`, `"package":"left-pad"`} {
		if log := g.read(g.proxyLog); !strings.Contains(log, want) {
			t.Errorf("agentproxyd did not log %s", want)
		}
	}
}

// registerPackageRules registers the agent VM with rules and no credential,
// and returns a trust bundle with the session CA added and the CA's file.
func (g *gwTopo) registerPackageRules(dir string, policy packagefirewall.Policy) (bundle, caFile string) {
	t := g.t
	t.Helper()
	caPEM, caKeyPEM, err := agentproxy.NewSessionCA(gwSandbox, packagefirewall.Hosts(), time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	system, err := os.ReadFile("/etc/ssl/certs/ca-certificates.crt")
	if err != nil {
		t.Fatal(err)
	}
	bundle, caFile = filepath.Join(dir, "bundle.pem"), filepath.Join(dir, "session-ca.pem")
	for path, data := range map[string]string{bundle: string(system) + caPEM, caFile: caPEM} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	body, err := json.Marshal(agentproxy.RegistrationRequest{AccountID: gwAccount, SandboxID: gwSandbox,
		Broker: &agentproxy.BrokerSpec{CACertPEM: caPEM, CAKeyPEM: caKeyPEM, Packages: &policy,
			Credentials: []agentproxy.BrokerCredential{agentproxy.PackageRulesMarker()}}})
	if err != nil {
		t.Fatal(err)
	}
	reg := "http://" + g.gwAddr.String() + ":15081/v1/registrations/" + g.agentIP.String()
	if got := g.in(g.node, "python3", g.script("register_packages.py", brokerRegister), reg, g.script("packages.json", string(body))); !strings.HasPrefix(got, "200 ") || !strings.Contains(got, `"packages":true`) {
		t.Fatalf("registration = %q", got)
	}
	return bundle, caFile
}

// writeMalwareList writes the list the way the refresh timer leaves it.
func writeMalwareList(t *testing.T, path string, reports ...packagefirewall.Advisory) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	enc := json.NewEncoder(gz)
	values := []any{map[string]any{"version": 1, "updated": time.Now(), "count": len(reports)}}
	for _, r := range reports {
		values = append(values, r)
	}
	for _, v := range values {
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func registryJSON(t *testing.T, url string, v any) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %v", url, res.StatusCode, err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatal(err)
	}
}

// npmTimes and pypiTimes are when each version was published, read past the
// gateway. A newest version older than the rule would prove nothing.
func npmTimes(t *testing.T, name string) map[string]time.Time {
	t.Helper()
	var doc struct {
		Time map[string]time.Time `json:"time"`
	}
	registryJSON(t, "https://registry.npmjs.org/"+name, &doc)
	return needRecent(t, name, doc.Time)
}

func pypiTimes(t *testing.T, name string) map[string]time.Time {
	t.Helper()
	var doc struct {
		Releases map[string][]struct {
			At time.Time `json:"upload_time_iso_8601"`
		} `json:"releases"`
	}
	registryJSON(t, "https://pypi.org/pypi/"+name+"/json", &doc)
	times := map[string]time.Time{}
	for v, files := range doc.Releases {
		if len(files) > 0 {
			times[v] = files[0].At
		}
	}
	return needRecent(t, name, times)
}

func needRecent(t *testing.T, name string, times map[string]time.Time) map[string]time.Time {
	t.Helper()
	delete(times, "modified")
	for _, at := range times {
		if at.After(time.Now().AddDate(0, 0, -packageAgeDays)) {
			return times
		}
	}
	t.Fatalf("%s has no version from the last %d days; choose another package", name, packageAgeDays)
	return nil
}
