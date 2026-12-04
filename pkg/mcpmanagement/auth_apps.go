package mcpmanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/authsettings"
)

// Application Auth tools (ADR-1190 amendment "Quickstart"). The reads ask the
// Auth app's public endpoints; setup runs `gregale auth init` through the
// CLI, which creates (or reuses) the database and the Auth app and returns
// the project files for the agent to write.

// authSetupTimeout covers creating a database (up to ten minutes) and
// deploying the Auth app.
const authSetupTimeout = 20 * time.Minute

var (
	authFrameworks = []string{"next", "react", "html", "node", "python"}
	databaseRef    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	// authHTTP reads an Auth app's public endpoints; a redirect is not followed.
	authHTTP = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

type authAppArgs struct {
	App string `json:"app" jsonschema:"Auth app slug"`
}

type authSetupArgs struct {
	App        string `json:"app" jsonschema:"Auth app slug to create, or an existing Auth app to reuse, for example shop-auth"`
	Framework  string `json:"framework" jsonschema:"The project's framework: next, react (Vite), html, node or python"`
	TypeScript bool   `json:"typescript,omitempty" jsonschema:"Return TypeScript files (the project has tsconfig.json)"`
	Src        bool   `json:"src,omitempty" jsonschema:"A Next.js or Node project that keeps its code under src/"`
	NextMajor  int    `json:"next_major,omitempty" jsonschema:"The project's Next.js major version; 16 and later get proxy instead of middleware"`
	FastAPI    bool   `json:"fastapi,omitempty" jsonschema:"A Python project that uses FastAPI"`
	ESM        bool   `json:"esm,omitempty" jsonschema:"A Node project whose package.json has type module"`
	Database   string `json:"database,omitempty" jsonschema:"Existing managed PostgreSQL name or ID; default reuses or creates <app>-db"`
	SiteURL    string `json:"site_url,omitempty" jsonschema:"URL users return to after sign-in; default the framework's local dev URL"`
	Region     string `json:"region,omitempty" jsonschema:"Region for a new database; omit for the platform default"`
	Confirm    bool   `json:"confirm,omitempty" jsonschema:"false returns what would be created and its cost; true creates it, after the user agreed"`
	Reason     string `json:"reason" jsonschema:"Why; at most 280 characters"`
}

func registerApplicationAuth(s *mcp.Server, m *management) {
	register(s, m, "gregale_auth_status", "Show an Auth app's URL, issuer, JWKS URL and audience, whether it is ready, and security warnings about its settings.", m.authStatus)
	register(s, m, "gregale_get_auth_config", "Read an Auth app's running settings: site and redirect URLs, sign-up, sign-in methods, password policy, second factors and branding. Secrets are never included.", m.authConfig)
	// Setup creates a database and an app for the whole account, so it needs
	// write consent that is not limited to some apps, the database scope on a
	// hosted grant, and a CLI to run.
	if m.opts.LocalCLI == nil || !m.opts.AllowWrites || m.opts.AllowedApps != nil {
		return
	}
	if m.remote() && !slices.Contains(m.opts.Capabilities, api.ScopeManagedPostgresManage) {
		return
	}
	registerTool(s, m, "gregale_auth_setup", "Set up Auth for a project: create (or reuse) a managed PostgreSQL database and an Auth app, and return the files that wire the project (the @gregale/auth SDK, a sign-in flow on the hosted pages, the Auth URL variable). Call first with confirm=false to get the plan and its cost, show it to the user, then call again with confirm=true; creating can take up to fifteen minutes. Write the returned files whose action is create; never overwrite the user's files.", false, m.authSetup)
}

func (m *management) authStatus(ctx context.Context, args authAppArgs) (any, error) {
	origin, err := m.authOrigin(ctx, args.App)
	if err != nil {
		return nil, err
	}
	issuer := origin + "/auth/v1"
	out := map[string]any{"app": args.App, "url": origin, "issuer": issuer, "jwks_url": issuer + "/.well-known/jwks.json", "audience": "authenticated"}
	status, _, err := authGet(ctx, origin+"/healthz")
	out["ready"] = err == nil && status == http.StatusOK
	if out["ready"] == true {
		if settings, err := authSettings(ctx, origin); err == nil {
			out["warnings"] = authWarnings(settings)
		}
	}
	return out, nil
}

func (m *management) authConfig(ctx context.Context, args authAppArgs) (any, error) {
	origin, err := m.authOrigin(ctx, args.App)
	if err != nil {
		return nil, err
	}
	return authSettings(ctx, origin)
}

// authOrigin is an app's public HTTPS origin, which serves its Auth app.
func (m *management) authOrigin(ctx context.Context, slug string) (string, error) {
	if !api.ValidAppSlug(slug) {
		return "", invalid("invalid_argument", "app must be a valid Gregale app slug")
	}
	app, err := m.client.GetApp(ctx, slug)
	if err != nil {
		return "", err
	}
	address := app.CanonicalURL
	if address == "" {
		address = app.URL
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", invalid("not_an_auth_app", "the app has no HTTPS URL an Auth app serves on")
	}
	return "https://" + u.Host, nil
}

func authGet(ctx context.Context, target string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := authHTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, body, err
}

// authSettings reads the Auth app's public /settings/v1.
func authSettings(ctx context.Context, origin string) (map[string]any, error) {
	status, body, err := authGet(ctx, origin+"/settings/v1")
	if err != nil {
		return nil, invalid("auth_unreachable", "could not reach the Auth app: "+err.Error())
	}
	var settings map[string]any
	if status != http.StatusOK || json.Unmarshal(body, &settings) != nil {
		return nil, invalid("not_an_auth_app", fmt.Sprintf("the app did not answer as an Auth app (status %d)", status))
	}
	keys, _ := settings["keys"].(map[string]any)
	if signing, _ := keys["signing"].(string); signing == "" {
		return nil, invalid("not_an_auth_app", "the app did not answer as an Auth app")
	}
	return settings, nil
}

// authWarnings are the CLI's `auth status` warnings.
func authWarnings(settings map[string]any) []string {
	warnings := []string{}
	signup, _ := settings["signup"].(map[string]any)
	email, _ := settings["email"].(map[string]any)
	if enabled, _ := signup["enabled"].(bool); enabled {
		configured, _ := email["configured"].(bool)
		autoconfirm, _ := signup["autoconfirm"].(bool)
		if !configured && !autoconfirm {
			warnings = append(warnings, "No email provider: sign-up confirmations, password resets and magic links fail (gregale auth config APP --email-provider resend|postmark --email-from FROM --email-api-key-stdin).")
		}
	}
	if enabled, _ := signup["enabled"].(bool); enabled && settings["captcha"] == nil {
		warnings = append(warnings, "CAPTCHA is off: bots can create users and try passwords from many addresses (gregale auth config APP --captcha turnstile|hcaptcha).")
	}
	password, _ := settings["password"].(map[string]any)
	if leaked, _ := password["leaked_password_check"].(bool); !leaked {
		warnings = append(warnings, "The leaked-password check is off (gregale auth config APP --leaked-password-check on).")
	}
	return warnings
}

func (m *management) authSetup(ctx context.Context, args authSetupArgs) (any, error) {
	command, err := authSetupCommand(args)
	if err != nil {
		return nil, err
	}
	stdout, err := m.runCLI(ctx, command, nil)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal(stdout, &result); err != nil {
		return nil, invalid("invalid_response", "the CLI returned an unreadable auth init result")
	}
	if !args.Confirm {
		return map[string]any{"plan": result, "next": "Show the user what will be created and its cost; after they agree, call gregale_auth_setup again with confirm=true."}, nil
	}
	// The CLI may not see the project (a hosted runner never does).
	result["note"] = "The files were not compared with the project: skip any path the project already has under any extension (and middleware or proxy for Next.js), add the dependency and env variable only if missing."
	return result, nil
}

// authSetupCommand is the `gregale auth init` command line for args.
func authSetupCommand(args authSetupArgs) ([]string, error) {
	switch {
	case !api.ValidAppSlug(args.App):
		return nil, invalid("invalid_argument", "app must be a valid Gregale app slug")
	case !slices.Contains(authFrameworks, args.Framework):
		return nil, invalid("invalid_argument", "framework must be next, react, html, node or python")
	case args.Database != "" && !databaseRef.MatchString(args.Database):
		return nil, invalid("invalid_argument", "database must be a managed PostgreSQL name or ID")
	case args.SiteURL != "" && !authsettings.RedirectURL(args.SiteURL):
		return nil, invalid("invalid_argument", "site_url must be HTTPS, or loopback HTTP, without credentials or a fragment")
	case args.Region != "" && !regionName.MatchString(args.Region):
		return nil, invalid("invalid_argument", "region must be a region name")
	case strings.TrimSpace(args.Reason) == "" || len([]rune(args.Reason)) > 280:
		return nil, invalid("invalid_argument", "reason is required and at most 280 characters")
	}
	command := []string{"auth", "init", args.App, "--framework", args.Framework, "--no-write"}
	for _, option := range [][2]string{{"--database", args.Database}, {"--site-url", args.SiteURL}, {"--region", args.Region}} {
		if option[1] != "" {
			command = append(command, option[0], option[1])
		}
	}
	if args.TypeScript {
		command = append(command, "--typescript")
	}
	if args.Src {
		command = append(command, "--src")
	}
	if args.NextMajor > 0 {
		command = append(command, "--next-major", fmt.Sprint(args.NextMajor))
	}
	if args.FastAPI {
		command = append(command, "--fastapi")
	}
	if args.ESM {
		command = append(command, "--esm")
	}
	if args.Confirm {
		return append(command, "--yes"), nil
	}
	return append(command, "--dry-run"), nil
}
