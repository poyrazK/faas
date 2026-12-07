package main_test

// adr: 20261202083459 §1 — `gregale sandbox browser proxies` adds a proxy
// from a URL read on stdin (never an argument) only with --accept-aup,
// lists proxies without URLs and deletes them; `sandbox session create
// --egress-proxy` asks for a web session through it.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeProxyAPI struct {
	mu      sync.Mutex
	added   []api.CreateSandboxEgressProxyRequest
	deleted []string
	created api.CreateSandboxRequest
	// captcha is the last PUT of CAPTCHA alert channels.
	captcha *api.SandboxBrowserChallengeChannels
	// orgCreated and orgDeleted are organization profile changes, by
	// "org/name".
	orgCreated, orgDeleted []string
}

func (f *fakeProxyAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-egress-proxies":
			var req api.CreateSandboxEgressProxyRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.added = append(f.added, req)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SandboxEgressProxy{Name: req.Name, Scheme: "http", Host: "proxy.example.com", Port: 3128, CreatedAt: time.Now()})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-egress-proxies":
			_ = json.NewEncoder(w).Encode(api.SandboxEgressProxyList{EgressProxies: []api.SandboxEgressProxy{
				{Name: "office", Scheme: "http", Host: "proxy.example.com", Port: 3128, CreatedAt: time.Now()}}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sandbox-egress-proxies/"):
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/v1/sandbox-egress-proxies/"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/sandbox-browser-challenge-channels":
			f.captcha = &api.SandboxBrowserChallengeChannels{}
			_ = json.NewDecoder(r.Body).Decode(f.captcha)
			out := api.SandboxBrowserChallengeChannelsView{Channels: []api.SandboxBrowserChallengeChannel{}}
			for _, n := range f.captcha.Channels {
				out.Channels = append(out.Channels, api.SandboxBrowserChallengeChannel{Name: n, Kind: "slack"})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-browser-challenge-channels":
			_ = json.NewEncoder(w).Encode(api.SandboxBrowserChallengeChannelsView{Channels: []api.SandboxBrowserChallengeChannel{{Name: "ops-slack", Kind: "slack"}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/orgs/acme/browser-profiles":
			var req api.CreateBrowserProfileRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.orgCreated = append(f.orgCreated, "acme/"+req.Name)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SandboxBrowserProfile{Name: req.Name})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/orgs/acme/browser-profiles":
			_ = json.NewEncoder(w).Encode(api.SandboxBrowserProfileList{Items: []api.SandboxBrowserProfile{{Name: "crm", LastUsedAt: time.Now()}}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/orgs/acme/browser-profiles/"):
			f.orgDeleted = append(f.orgDeleted, "acme/"+strings.TrimPrefix(r.URL.Path, "/v1/orgs/acme/browser-profiles/"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			_ = json.NewDecoder(r.Body).Decode(&f.created)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: "sbx-1", State: "queued", Kind: "ephemeral"})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	old := *main.OsStdin
	t.Cleanup(func() { *main.OsStdin = old })
}

func TestSandboxBrowserProxiesAddListRm(t *testing.T) {
	f := &fakeProxyAPI{}
	f.serve(t)
	const proxyURL = "http://user:secret@proxy.example.com:3128"
	*main.OsStdin = strings.NewReader(proxyURL + "\n")
	if code := main.Run([]string{"sandbox-browser", "proxies", "add", "office"}); code == 0 || len(f.added) != 0 {
		t.Fatalf("add without --accept-aup = %d, added %+v", code, f.added)
	}
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "proxies", "add", "office", "--accept-aup"})
	restore()
	if code != 0 || len(f.added) != 1 || f.added[0] != (api.CreateSandboxEgressProxyRequest{Name: "office", URL: proxyURL, AcceptAUP: true}) {
		t.Fatalf("add = %d, added %+v", code, f.added)
	}
	if strings.Contains(out.String(), "secret") || !strings.Contains(out.String(), "--egress-proxy office") {
		t.Fatalf("add printed:\n%s", out)
	}
	*main.OsStdin = strings.NewReader("")
	if code := main.Run([]string{"sandbox-browser", "proxies", "add", "home", "--accept-aup"}); code == 0 || len(f.added) != 1 {
		t.Fatalf("add with nothing on stdin = %d", code)
	}
	out, restore = main.CaptureStdout(t)
	code = main.Run([]string{"sandbox-browser", "proxies", "list"})
	restore()
	if code != 0 || !strings.Contains(out.String(), "office") || !strings.Contains(out.String(), "proxy.example.com:3128") {
		t.Fatalf("list = %d:\n%s", code, out)
	}
	if code := main.Run([]string{"sandbox-browser", "proxies", "rm", "office"}); code != 0 || len(f.deleted) != 1 || f.deleted[0] != "office" {
		t.Fatalf("rm = %d, deleted %v", code, f.deleted)
	}
}

func TestSandboxSessionCreateWithEgressProxy(t *testing.T) {
	f := &fakeProxyAPI{}
	f.serve(t)
	if code := main.Run([]string{"sandbox-sessions", "create", "--egress-proxy", "office"}); code != 0 ||
		f.created.Network == nil || f.created.Network.Mode != "web" || f.created.Network.EgressProxy != "office" {
		t.Fatalf("create = %d, request %+v", code, f.created)
	}
	if code := main.Run([]string{"sandbox-sessions", "create", "--network", "none", "--egress-proxy", "office"}); code == 0 {
		t.Fatal("an egress proxy on a none-mode session was asked for")
	}
}

// adr: 20261202083459 §3 — captcha-channels lists, replaces and clears the
// channels CAPTCHA alerts also go to.
func TestSandboxBrowserCaptchaChannels(t *testing.T) {
	f := &fakeProxyAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "captcha-channels", "list"})
	restore()
	if code != 0 || !strings.Contains(out.String(), "ops-slack") {
		t.Fatalf("list = %d:\n%s", code, out)
	}
	if code := main.Run([]string{"sandbox-browser", "captcha-channels", "set", "ops-slack", "oncall"}); code != 0 || f.captcha == nil ||
		strings.Join(f.captcha.Channels, ",") != "ops-slack,oncall" {
		t.Fatalf("set = %d, request %+v", code, f.captcha)
	}
	if code := main.Run([]string{"sandbox-browser", "captcha-channels", "clear"}); code != 0 || f.captcha.Channels == nil || len(f.captcha.Channels) != 0 {
		t.Fatalf("clear = %d, request %+v", code, f.captcha)
	}
	if code := main.Run([]string{"sandbox-browser", "captcha-channels", "set"}); code == 0 {
		t.Fatal("set without a channel succeeded")
	}
}

// adr: 20261203195815 §3 — profiles --org lists, creates and deletes an
// organization's profiles; create is only for an organization's.
func TestSandboxBrowserOrgProfiles(t *testing.T) {
	f := &fakeProxyAPI{}
	f.serve(t)
	if code := main.Run([]string{"sandbox-browser", "profiles", "create", "crm"}); code == 0 || len(f.orgCreated) != 0 {
		t.Fatalf("create without --org = %d", code)
	}
	if code := main.Run([]string{"sandbox-browser", "profiles", "create", "crm", "--org", "acme"}); code != 0 ||
		strings.Join(f.orgCreated, ",") != "acme/crm" {
		t.Fatalf("create = %d, created %v", code, f.orgCreated)
	}
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "profiles", "list", "--org", "acme"})
	restore()
	if code != 0 || !strings.Contains(out.String(), "crm") {
		t.Fatalf("list = %d:\n%s", code, out)
	}
	if code := main.Run([]string{"sandbox-browser", "profiles", "rm", "crm", "--org", "acme"}); code != 0 ||
		strings.Join(f.orgDeleted, ",") != "acme/crm" {
		t.Fatalf("rm = %d, deleted %v", code, f.orgDeleted)
	}
}

// adr: 20261203195815 §2, §4 — session create asks for a browser with an
// organization's profile, an action cap and a lifetime.
func TestSandboxSessionCreateBrowserCaps(t *testing.T) {
	f := &fakeProxyAPI{}
	f.serve(t)
	if code := main.Run([]string{"sandbox-sessions", "create", "--network", "web", "--browser", "--profile", "crm", "--profile-org", "acme",
		"--profile-mode", "read_only", "--max-actions", "40", "--lifetime", "90s"}); code != 0 {
		t.Fatalf("create = %d", code)
	}
	want := api.SandboxBrowserProfileRef{Name: "crm", Mode: "read_only", Org: "acme"}
	if c := f.created; !c.Browser || c.MaxActions != 40 || c.LifetimeS != 90 || c.BrowserProfile == nil || *c.BrowserProfile != want {
		t.Fatalf("request %+v", c)
	}
	for _, args := range [][]string{
		{"--profile", "crm"},
		{"--browser", "--profile-org", "acme"},
		{"--browser", "--max-actions", "-1"},
	} {
		if code := main.Run(append([]string{"sandbox-sessions", "create"}, args...)); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}

// adr: 20261204171327 §5 — create states a locale, timezone and location;
// a proxy names the country it exits in.
func TestSandboxSessionCreateLocale(t *testing.T) {
	f := &fakeProxyAPI{}
	f.serve(t)
	if code := main.Run([]string{"sandbox-sessions", "create", "--browser", "--locale", "de-DE", "--timezone", "Europe/Berlin",
		"--geolocation", "52.52, 13.405,50"}); code != 0 {
		t.Fatalf("create = %d", code)
	}
	want := api.SandboxGeolocation{Latitude: 52.52, Longitude: 13.405, Accuracy: 50}
	if c := f.created; c.Locale != "de-DE" || c.Timezone != "Europe/Berlin" || c.Geolocation == nil || *c.Geolocation != want {
		t.Fatalf("request %+v", c)
	}
	f.created = api.CreateSandboxRequest{}
	if code := main.Run([]string{"sandbox-sessions", "create", "--browser", "--geolocation", "1,2"}); code != 0 ||
		f.created.Geolocation == nil || *f.created.Geolocation != (api.SandboxGeolocation{Latitude: 1, Longitude: 2}) {
		t.Fatalf("no accuracy = %d %+v", code, f.created.Geolocation)
	}
	// A southern or western coordinate is the flag's value, not a flag.
	f.created = api.CreateSandboxRequest{}
	if code := main.Run([]string{"sandbox-sessions", "create", "--browser", "--geolocation", "-33.86,-151.2", "--locale", "en-AU"}); code != 0 ||
		f.created.Geolocation == nil || *f.created.Geolocation != (api.SandboxGeolocation{Latitude: -33.86, Longitude: -151.2}) || f.created.Locale != "en-AU" {
		t.Fatalf("southern = %d %+v", code, f.created)
	}
	for _, geo := range []string{"1", "1,2,3,4", "north,2", "1,2,0", "1,2,x", "NaN,2", "1,Inf"} {
		if code := main.Run([]string{"sandbox-sessions", "create", "--browser", "--geolocation", geo}); code == 0 {
			t.Errorf("--geolocation %q was accepted", geo)
		}
	}
	*main.OsStdin = strings.NewReader("http://proxy.example.com:3128\n")
	if code := main.Run([]string{"sandbox-browser", "proxies", "add", "berlin", "--accept-aup", "--country", "de"}); code != 0 ||
		len(f.added) != 1 || f.added[0].Country != "DE" {
		t.Fatalf("add = %d, added %+v", code, f.added)
	}
}
