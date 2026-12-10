// adr: 20261208082038 amendment 2 — browser sign-in offers sandboxes:write
// unticked, only where the bridge can list the sandbox write tools, and an
// apid that predates the scope gets a sign-in without it.
package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestConsentPageOffersSandboxesUnticked(t *testing.T) {
	const box = `name="capability" value="sandboxes:write"`
	offered := consentPage(consentView{Native: true, OfferSandboxes: true, RequestID: "r", CSRF: "c", ConsentAction: "/oauth/consent"})
	i := strings.Index(offered, box)
	if i < 0 {
		t.Fatalf("no sandbox checkbox:\n%s", offered)
	}
	if label := offered[i:]; strings.Contains(label[:strings.Index(label, ">")], "checked") {
		t.Fatal("the sandbox checkbox starts ticked; sandboxes are opt-in")
	}
	if page := consentPage(consentView{Native: true, RequestID: "r", CSRF: "c", ConsentAction: "/oauth/consent"}); strings.Contains(page, box) {
		t.Fatal("sandbox checkbox shown on a bridge that cannot list the sandbox tools")
	}
}

func TestOffersSandboxesNeedsWritesAndTheToolset(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writes   bool
		toolsets []string
		want     bool
	}{
		{"all", true, []string{ToolsetAll}, true},
		{"sandbox listed", true, []string{ToolsetCore, ToolsetSandbox}, true},
		{"read-only bridge", false, []string{ToolsetAll}, false},
		{"no sandbox toolset", true, []string{ToolsetCore}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &remoteServer{opts: HTTPOptions{AllowWrites: tc.writes, Toolsets: tc.toolsets}}
			if got := r.offersSandboxes(); got != tc.want {
				t.Fatalf("offersSandboxes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSandboxChoice(t *testing.T) {
	offering := &remoteServer{opts: HTTPOptions{AllowWrites: true, Toolsets: []string{ToolsetAll}}}
	notOffering := &remoteServer{opts: HTTPOptions{AllowWrites: true, Toolsets: []string{ToolsetCore}}}
	ticked := []string{api.ScopeUsageRead, api.ScopeSandboxesWrite}
	for _, tc := range []struct {
		name     string
		r        *remoteServer
		caps     []string
		spec     string
		wantCaps []string
		wantSpec string
	}{
		{"default toolsets gain sandbox", offering, ticked, "", ticked, "core,sandbox"},
		{"chosen toolsets gain sandbox", offering, ticked, "core,release", ticked, "core,release,sandbox"},
		{"sandbox already chosen", offering, ticked, "core,sandbox", ticked, "core,sandbox"},
		{"all", offering, ticked, "all", ticked, "all"},
		{"not ticked", offering, []string{api.ScopeUsageRead}, "", []string{api.ScopeUsageRead}, ""},
		{"not offered: dropped", notOffering, ticked, "", []string{api.ScopeUsageRead}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caps, spec := tc.r.sandboxChoice(tc.caps, tc.spec)
			if !slices.Equal(caps, tc.wantCaps) || spec != tc.wantSpec {
				t.Fatalf("sandboxChoice = %v %q, want %v %q", caps, spec, tc.wantCaps, tc.wantSpec)
			}
		})
	}
}

// A sandboxes:write grant reaches the sandbox tools without deploy consent;
// app and organization consent still do not delegate them.
func TestSandboxAccessWithSandboxWrites(t *testing.T) {
	inspect := &EnvironmentConsent{Named: map[string]EnvironmentGrant{}}
	for _, tc := range []struct {
		name string
		opts Options
		ok   bool
	}{
		{"inspect-only grant", Options{Environments: inspect}, false},
		{"inspect-only grant with sandboxes:write", Options{Environments: inspect, SandboxWrites: true}, true},
		{"app consent with sandboxes:write", Options{AllowedApps: map[string]string{"a": "a"}, SandboxWrites: true}, false},
		{"org with sandboxes:write", Options{Org: "acme", SandboxWrites: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := (&management{opts: tc.opts}).sandboxAccess(); (err == nil) != tc.ok {
				t.Fatalf("sandboxAccess = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestSignInWithoutSandboxesOnAnOlderAPI(t *testing.T) {
	var mints [][]string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var input api.CliAuthCodeRequest
		_ = json.NewDecoder(req.Body).Decode(&input)
		mints = append(mints, input.Scopes)
		if slices.Contains(input.Scopes, api.ScopeSandboxesWrite) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid request", "unknown scope"))
			return
		}
		_ = json.NewEncoder(w).Encode(api.CliAuthCodeResponse{Code: "MCP20-x", URL: "https://console.example/cli-auth"})
	}))
	defer backend.Close()
	client := api.NewClient(backend.URL, "")
	code, _, caps, err := mintNativeCodeOrWithoutSandboxes(context.Background(), client, false, []string{api.ScopeUsageRead, api.ScopeSandboxesWrite})
	if err != nil || code.Code == "" {
		t.Fatalf("mint = %+v, %v", code, err)
	}
	if !slices.Equal(caps, []string{api.ScopeUsageRead}) {
		t.Fatalf("capabilities = %v; the review page must not list sandboxes", caps)
	}
	if len(mints) != 2 || slices.Contains(mints[1], api.ScopeSandboxesWrite) {
		t.Fatalf("mints = %v", mints)
	}
}
