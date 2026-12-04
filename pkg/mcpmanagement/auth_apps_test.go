package mcpmanagement

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
)

// authInitCLI fakes `gregale auth init`.
type authInitCLI struct {
	mu    sync.Mutex
	calls [][]string
}

func (c *authInitCLI) cli(_ context.Context, args []string, _ []byte) (LocalCLIResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, args)
	result := map[string]any{"app": map[string]any{"name": args[2], "action": "create"}, "database": map[string]any{"name": args[2] + "-db", "action": "create"}, "cost": "a development database"}
	if slices.Contains(args, "--yes") {
		result["url"] = "https://" + args[2] + ".gregale.app"
		result["files"] = []map[string]any{{"path": "app/sign-in/page.tsx", "action": "create", "content": "'use client'"}}
	}
	out, _ := json.Marshal(result)
	return LocalCLIResult{Stdout: out}, nil
}

func TestAuthToolsListing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writes bool
		mutate func(*Options)
		setup  bool
	}{
		{"local writes", true, func(*Options) {}, true},
		{"local read-only", false, func(*Options) {}, false},
		{"app consent", true, func(o *Options) { o.AllowedApps = map[string]string{"alpha": "app-one"} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLocalFixture(t, true, "")
			cs, ctx := f.connect(t, tc.writes, func(o *Options) { o.LocalCLI = (&authInitCLI{}).cli; o.Toolsets = []string{ToolsetProvision} }, tc.mutate)
			tools := listedTools(t, ctx, cs)
			if tools["gregale_auth_setup"] != tc.setup || !tools["gregale_auth_status"] || !tools["gregale_get_auth_config"] {
				t.Fatalf("setup=%v status=%v config=%v", tools["gregale_auth_setup"], tools["gregale_auth_status"], tools["gregale_get_auth_config"])
			}
		})
	}
}

func TestAuthSetupPlansThenCreates(t *testing.T) {
	cli := &authInitCLI{}
	f := newLocalFixture(t, true, "")
	cs, ctx := f.connect(t, true, func(o *Options) { o.LocalCLI = cli.cli; o.Toolsets = []string{ToolsetProvision} })
	args := map[string]any{"app": "shop-auth", "framework": "next", "typescript": true, "reason": "add sign-in"}
	plan := callTool(t, ctx, cs, "gregale_auth_setup", args, false)
	if !strings.Contains(string(plan["plan"]), `"cost"`) || !strings.Contains(string(plan["next"]), "confirm=true") {
		t.Fatalf("plan = %v", plan)
	}
	args["confirm"] = true
	created := callTool(t, ctx, cs, "gregale_auth_setup", args, false)
	if !strings.Contains(string(created["files"]), "app/sign-in/page.tsx") || !strings.Contains(string(created["note"]), "not compared with the project") {
		t.Fatalf("created = %v", created)
	}
	want := [][]string{
		{"auth", "init", "shop-auth", "--framework", "next", "--no-write", "--typescript", "--dry-run"},
		{"auth", "init", "shop-auth", "--framework", "next", "--no-write", "--typescript", "--yes"},
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()
	if len(cli.calls) != 2 || !slices.Equal(cli.calls[0], want[0]) || !slices.Equal(cli.calls[1], want[1]) {
		t.Fatalf("calls = %v", cli.calls)
	}
}

func TestAuthSetupCommandValidates(t *testing.T) {
	good := authSetupArgs{App: "shop-auth", Framework: "python", Database: "shop-db", SiteURL: "https://shop.example.com", Region: "us-east", Reason: "sign-in"}
	command, err := authSetupCommand(good)
	if err != nil || strings.Join(command, " ") != "auth init shop-auth --framework python --no-write --database shop-db --site-url https://shop.example.com --region us-east --dry-run" {
		t.Fatalf("command = %v, %v", command, err)
	}
	flagged := authSetupArgs{App: "shop-auth", Framework: "next", NextMajor: 16, Src: true, Confirm: true, Reason: "sign-in"}
	if command, err := authSetupCommand(flagged); err != nil || strings.Join(command, " ") != "auth init shop-auth --framework next --no-write --src --next-major 16 --yes" {
		t.Fatalf("flagged command = %v, %v", command, err)
	}
	python := authSetupArgs{App: "api-auth", Framework: "python", FastAPI: true, Reason: "sign-in"}
	if command, err := authSetupCommand(python); err != nil || !slices.Contains(command, "--fastapi") {
		t.Fatalf("python command = %v, %v", command, err)
	}
	for name, mutate := range map[string]func(*authSetupArgs){
		"app":       func(a *authSetupArgs) { a.App = "Shop Auth" },
		"framework": func(a *authSetupArgs) { a.Framework = "rails" },
		"database":  func(a *authSetupArgs) { a.Database = "--yes" },
		"site url":  func(a *authSetupArgs) { a.SiteURL = "http://shop.example.com" },
		"region":    func(a *authSetupArgs) { a.Region = "US East" },
		"reason":    func(a *authSetupArgs) { a.Reason = " " },
	} {
		args := good
		mutate(&args)
		if _, err := authSetupCommand(args); err == nil {
			t.Errorf("%s: accepted %+v", name, args)
		}
	}
}

func TestAuthWarnings(t *testing.T) {
	settings := map[string]any{"signup": map[string]any{"enabled": true}, "password": map[string]any{"leaked_password_check": false}}
	if got := authWarnings(settings); len(got) != 3 || !strings.Contains(got[0], "No email provider") {
		t.Fatalf("warnings = %v", got)
	}
	settings = map[string]any{"signup": map[string]any{"enabled": true}, "captcha": map[string]any{"provider": "turnstile"}, "password": map[string]any{"leaked_password_check": true}, "email": map[string]any{"configured": true}}
	if got := authWarnings(settings); len(got) != 0 {
		t.Fatalf("warnings = %v", got)
	}
	// Autoconfirm needs no email to sign people up.
	settings = map[string]any{"signup": map[string]any{"enabled": true, "autoconfirm": true}, "captcha": map[string]any{"provider": "turnstile"}, "password": map[string]any{"leaked_password_check": true}}
	if got := authWarnings(settings); len(got) != 0 {
		t.Fatalf("warnings = %v", got)
	}
}
