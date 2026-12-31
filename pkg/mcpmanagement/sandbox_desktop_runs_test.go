package mcpmanagement

// adr: 20261215080439 amendment 7 — without sandbox_id a desktop run opens
// its own session, and only then takes what shapes one.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDesktopRunRequest(t *testing.T) {
	base := desktopRunStartArgs{desktopRunCallArgs: desktopRunCallArgs{Goal: "count the leads", IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "m"}}
	own := base
	own.Resolution, own.DesktopProfile, own.DesktopProfileMode, own.Record = "1280x800", "work", "read_only", true
	own.Credentials = []browserRunCredentialArgs{{Name: "crm", Hosts: []string{"crm.example.com"}, Group: "crm", Key: "PASSWORD"}}
	req, err := desktopRunRequest(own)
	if err != nil {
		t.Fatal(err)
	}
	if req.Resolution != "1280x800" || !req.Record || req.DesktopProfile == nil || req.DesktopProfile.Mode != "read_only" ||
		req.Network == nil || req.Network.Mode != api.SandboxNetworkWeb {
		t.Errorf("request %+v", req)
	}
	if c := req.Credentials; len(c) != 1 || !c[0].Typed() || c[0].Secret == nil || c[0].Secret.Key != "PASSWORD" {
		t.Errorf("credentials %+v", c)
	}
	onSession := base
	onSession.SandboxID = "sbx-1"
	if _, err := desktopRunRequest(onSession); err != nil {
		t.Errorf("a run on a session: %v", err)
	}
	for name, change := range map[string]func(*desktopRunStartArgs){
		"no goal":                  func(a *desktopRunStartArgs) { a.Goal = "" },
		"a mode without a profile": func(a *desktopRunStartArgs) { a.DesktopProfileMode = "read_only" },
		"a login without a group":  func(a *desktopRunStartArgs) { a.Credentials = []browserRunCredentialArgs{{Name: "crm", Key: "K"}} },
		"a screen for a session":   func(a *desktopRunStartArgs) { a.SandboxID, a.Resolution = "sbx-1", "1280x800" },
		"a recording of a session": func(a *desktopRunStartArgs) { a.SandboxID, a.Record = "sbx-1", true },
		"a bad session":            func(a *desktopRunStartArgs) { a.SandboxID = "../x" },
		"files for a session": func(a *desktopRunStartArgs) {
			a.SandboxID, a.Files = "sbx-1", []desktopRunFileArgs{{Name: "a", Content: "x"}}
		},
		"a file outside /workspace": func(a *desktopRunStartArgs) { a.Files = []desktopRunFileArgs{{Name: "../a", Content: "x"}} },
		"a file twice":              func(a *desktopRunStartArgs) { a.Files = []desktopRunFileArgs{{Name: "a"}, {Name: "a"}} },
		"a file that is no base64":  func(a *desktopRunStartArgs) { a.Files = []desktopRunFileArgs{{Name: "a", ContentBase64: "%"}} },
		"files and a snapshot": func(a *desktopRunStartArgs) {
			a.Files, a.SnapshotID = []desktopRunFileArgs{{Name: "a"}}, "193cacae-17d5-41b7-a351-47e4a9d077cc"
		},
		"too many bytes": func(a *desktopRunStartArgs) {
			a.Files = []desktopRunFileArgs{{Name: "a", Content: strings.Repeat("x", api.SandboxDesktopRunInlineFilesMaxBytes+1)}}
		},
	} {
		bad := base
		change(&bad)
		if _, err := desktopRunRequest(bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
