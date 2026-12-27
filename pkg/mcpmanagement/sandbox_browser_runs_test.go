package mcpmanagement

// adr: 20261223230500 §6 — an MCP client starts a browser run in one call;
// a login is named by its secret group and never given as a value.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// validBrowserRun is the start tool's request, validated as the tool does.
func validBrowserRun(a browserRunStartArgs, inputs map[string]string) (api.SandboxBrowserRunRequest, error) {
	req, err := browserRunRequest(a, inputs)
	if problem := api.ValidateSandboxBrowserRunCall(&req); err == nil && problem != "" {
		err = invalid("invalid_argument", problem)
	}
	return req, err
}

func TestBrowserRunRequest(t *testing.T) {
	args := browserRunStartArgs{StartURL: "https://shop.example.com", Goal: "price", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "m",
		BrowserProfile: "shop", BrowserProfileMode: "read_only", Record: true,
		Credentials: []browserRunCredentialArgs{{Name: "shop", Hosts: []string{"login.example.com"}, Group: "shop", Key: "PASSWORD"}}}
	req, err := validBrowserRun(args, nil)
	if err != nil {
		t.Fatal(err)
	}
	if req.StartURL != args.StartURL || req.View != api.SandboxBrowserRunViewText || req.Confirm != api.SandboxBrowserRunConfirmAsk ||
		!req.Record || req.BrowserProfile == nil || req.BrowserProfile.Mode != "read_only" {
		t.Errorf("request %+v", req)
	}
	if c := req.Credentials; len(c) != 1 || !c[0].Typed() || c[0].Secret == nil || c[0].Secret.Group != "shop" || c[0].Secret.Key != "PASSWORD" {
		t.Errorf("credentials %+v", c)
	}
	for name, change := range map[string]func(*browserRunStartArgs){
		"a private page":           func(a *browserRunStartArgs) { a.StartURL = "http://10.0.0.1/" },
		"no goal":                  func(a *browserRunStartArgs) { a.Goal = "" },
		"an unknown view":          func(a *browserRunStartArgs) { a.View = "video" },
		"a mode without a profile": func(a *browserRunStartArgs) { a.BrowserProfile = "" },
		"a login without a group": func(a *browserRunStartArgs) {
			a.Credentials = []browserRunCredentialArgs{{Name: "shop", Key: "PASSWORD"}}
		},
	} {
		bad := args
		change(&bad)
		if _, err := validBrowserRun(bad, nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
