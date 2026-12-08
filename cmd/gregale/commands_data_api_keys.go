package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Supabase client compatibility (ADR-20261208120000). The publishable key and
// the Auth URL are plain runtime variables, not sealed secrets: the key grants
// only what a request without a token gets, so owners and agents can read it
// back with `data-api keys`.
const (
	dataAPIPublishableKeyEnv = "DATA_API_PUBLISHABLE_KEY"
	dataAPIAuthURLEnv        = "DATA_API_AUTH_URL"
)

// newDataAPIPublishableKey is "gpk_" and 32 random bytes, the shape the
// runtime's publishableKeyConfig accepts.
func newDataAPIPublishableKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "gpk_" + base64.RawURLEncoding.EncodeToString(raw), nil
}

type dataAPIKeysReceipt struct {
	App            string `json:"app"`
	Scope          string `json:"scope"`
	URL            string `json:"url,omitempty"`
	PublishableKey string `json:"publishable_key,omitempty"`
	AuthURL        string `json:"auth_url,omitempty"`
	Changed        bool   `json:"changed"`
	Restarted      bool   `json:"restarted"`
	Parked         bool   `json:"parked"`
	WakeID         string `json:"wake_id,omitempty"`
}

// storeDataAPIClientSettings writes the publishable key and, when an Auth app
// verifies the API's tokens, its /auth/v1 URL.
func storeDataAPIClientSettings(ctx context.Context, client *api.Client, app, scope, publishableKey, authURL string) error {
	if publishableKey != "" {
		if err := client.PutAppEnvInScope(ctx, app, scope, dataAPIPublishableKeyEnv, publishableKey); err != nil {
			return fmt.Errorf("store the publishable key: %w", err)
		}
	}
	if authURL != "" {
		if err := client.PutAppEnvInScope(ctx, app, scope, dataAPIAuthURLEnv, authURL); err != nil {
			return fmt.Errorf("store the Auth URL: %w", err)
		}
	}
	return nil
}

// dataAPIPublishableKeyFor returns the API's stored publishable key, or a
// new one when it has none.
func dataAPIPublishableKeyFor(ctx context.Context, client *api.Client, app, scope string) (string, error) {
	env, err := client.GetAppsSlugEnvValues(ctx, app, scope)
	if err != nil {
		return "", fmt.Errorf("read the stored publishable key: %w", err)
	}
	for _, entry := range env.Env {
		if entry.Key == dataAPIPublishableKeyEnv && entry.Value != nil && *entry.Value != "" {
			return *entry.Value, nil
		}
	}
	return newDataAPIPublishableKey()
}

// dataAPIAuthForwardSecretEnv holds the secret a Data API signs its
// clients' addresses with on forwarded /auth/v1 requests; the Auth app holds
// the same value as dataAPIAuthForwarderEnv(API).
const dataAPIAuthForwardSecretEnv = "DATA_API_AUTH_FORWARD_SECRET"

// dataAPIAuthForwarderEnv names the Auth app secret for one forwarding API.
func dataAPIAuthForwarderEnv(dataApp string) string {
	return "AUTH_FORWARDER_SECRET_" + strings.ToUpper(strings.ReplaceAll(dataApp, "-", "_"))
}

// linkDataAPIAuthForwarding gives a Data API and its Auth app a new shared
// secret, so the Auth app counts each forwarded sign-in under the client's
// address rather than the Data API's (the edge stamps the latter). The
// Auth app restarts fresh to read it unless noRestart; a parked one reads it
// on its next wake.
func linkDataAPIAuthForwarding(ctx context.Context, client *api.Client, dataApp, authApp, scope string, noRestart bool) error {
	// Already linked (a resumed create, or keys --auth run again): keep the
	// secret, so nothing restarts and forwarded sign-ins keep their address.
	// Only the names are readable; a pair set by these commands matches.
	authHas, err := hasAppSecret(ctx, client, authApp, scope, dataAPIAuthForwarderEnv(dataApp))
	if err != nil {
		return err
	}
	dataHas, err := hasAppSecret(ctx, client, dataApp, scope, dataAPIAuthForwardSecretEnv)
	if err != nil || (authHas && dataHas) {
		return err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	secret := hex.EncodeToString(raw)
	// Overwrite the side that holds an old secret first: if the second write
	// fails, that side is still missing and the next run links both again,
	// instead of finding a mismatched pair that looks linked.
	writes := []struct{ app, key string }{
		{authApp, dataAPIAuthForwarderEnv(dataApp)},
		{dataApp, dataAPIAuthForwardSecretEnv},
	}
	if dataHas {
		writes[0], writes[1] = writes[1], writes[0]
	}
	for _, w := range writes {
		if err := client.SetSecretWithScope(ctx, w.app, w.key, secret, scope); err != nil {
			return fmt.Errorf("store the forwarding secret on %s: %w", w.app, err)
		}
	}
	if noRestart {
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "Restart %s (gregale restart %s) so it trusts the sign-in addresses %s forwards.\n", authApp, authApp, dataApp)
		}
		return nil
	}
	if !jsonOutput {
		fmt.Fprintf(os.Stderr, "Restarting %s so it trusts the sign-in addresses %s forwards.\n", authApp, dataApp)
	}
	if _, _, err := restartDataAPISettings(ctx, client, authApp); err != nil {
		return fmt.Errorf("restart %s so it reads the forwarding secret (gregale restart %s): %w", authApp, authApp, err)
	}
	return nil
}

// hasAppSecret reports whether app holds a secret named key in scope.
func hasAppSecret(ctx context.Context, client *api.Client, app, scope, key string) (bool, error) {
	secrets, err := client.ListSecretsWithScope(ctx, app, scope)
	if err != nil {
		return false, fmt.Errorf("list the secrets of %s: %w", app, err)
	}
	for _, secret := range secrets.Secrets {
		if secret.Key == key && (secret.Scope == "" || secret.Scope == scope) {
			return true, nil
		}
	}
	return false, nil
}

// storeDataAPIVerifier points the API's token checks (issuer, JWKS,
// audience) at an Auth app.
func storeDataAPIVerifier(ctx context.Context, client *api.Client, app, scope string, auth authIssuer) error {
	for key, value := range map[string]string{"DATA_API_ISSUER": auth.Issuer, "DATA_API_JWKS_URL": auth.JWKSURL, "DATA_API_AUDIENCE": auth.Audience} {
		if err := client.SetSecretWithScope(ctx, app, key, value, scope); err != nil {
			return fmt.Errorf("store %s: %w", key, err)
		}
	}
	return nil
}

func cmdDataAPIKeys(args []string) int {
	fs := newFlagSet("data-api keys", flag.ContinueOnError)
	scope := fs.String("scope", api.DefaultEnvScope, "environment scope")
	rotate := fs.Bool("rotate", false, "create the publishable key, or replace it")
	authApp := fs.String("auth", "", "serve this Gregale Auth app at URL/auth/v1 for supabase-js")
	noRestart := fs.Bool("no-restart", false, "store settings without a fresh restart")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || api.ValidateScope(*scope) != nil {
		PrintUsage(os.Stderr, "usage: gregale data-api keys NAME [--rotate] [--auth APP] [--env SCOPE] [--no-restart]", "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	receipt := dataAPIKeysReceipt{App: fs.Arg(0), Scope: *scope}
	app, err := client.GetApp(ctx, receipt.App)
	if err != nil {
		return printErr("Could not read the Data API app", err)
	}
	receipt.URL = dataAPIAppURL(app)
	newKey, authURL := "", ""
	var verifier authIssuer
	if *rotate {
		if newKey, err = newDataAPIPublishableKey(); err != nil {
			return printErr("Could not generate a publishable key", err)
		}
	}
	if *authApp != "" {
		resolved, resolveErr := resolveAuthIssuer(ctx, client, *authApp)
		if resolveErr != nil {
			return printErr("Could not resolve the Auth app", resolveErr)
		}
		authURL, verifier = resolved.Issuer, resolved
	}
	if err = storeDataAPIClientSettings(ctx, client, receipt.App, *scope, newKey, authURL); err != nil {
		return printErr("Could not store the client settings", err)
	}
	if authURL != "" {
		// Tokens supabase-js gets from URL/auth/v1 must verify: the API
		// trusts the same Auth app it serves, as create --auth sets it up.
		if err = storeDataAPIVerifier(ctx, client, receipt.App, *scope, verifier); err != nil {
			return printErr("Could not store the token verifier", err)
		}
		if err = linkDataAPIAuthForwarding(ctx, client, receipt.App, *authApp, *scope, *noRestart); err != nil {
			return printErr("Could not link the Auth app", err)
		}
	}
	receipt.Changed = newKey != "" || authURL != ""
	if err = readDataAPIClientSettings(ctx, client, &receipt); err != nil {
		return printErr("Could not read the client settings", err)
	}
	var restartErr error
	if receipt.Changed && !*noRestart {
		restart, parked, rErr := restartDataAPISettings(ctx, client, receipt.App)
		restartErr = rErr
		receipt.Restarted, receipt.Parked, receipt.WakeID = rErr == nil && !parked, parked, restart.WakeID
	}
	return printDataAPIKeys(receipt, restartErr)
}

func readDataAPIClientSettings(ctx context.Context, client *api.Client, receipt *dataAPIKeysReceipt) error {
	env, err := client.GetAppsSlugEnvValues(ctx, receipt.App, receipt.Scope)
	if err != nil {
		return err
	}
	for _, entry := range env.Env {
		if entry.Value == nil {
			continue
		}
		switch entry.Key {
		case dataAPIPublishableKeyEnv:
			receipt.PublishableKey = *entry.Value
		case dataAPIAuthURLEnv:
			receipt.AuthURL = *entry.Value
		}
	}
	return nil
}

func printDataAPIKeys(receipt dataAPIKeysReceipt, restartErr error) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 || restartErr == nil {
			return code
		}
		return printErr("Client settings stored; fresh restart failed", restartErr)
	}
	_, _ = fmt.Fprintf(osStdout, "URL:             %s\n", receipt.URL)
	if receipt.PublishableKey == "" {
		_, _ = fmt.Fprintf(osStdout, "Publishable key: none (create one with gregale data-api keys %s --rotate)\n", receipt.App)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Publishable key: %s\n", receipt.PublishableKey)
	}
	if receipt.AuthURL == "" {
		_, _ = fmt.Fprintf(osStdout, "Auth:            not served at URL/auth/v1 (set it with gregale data-api keys %s --auth APP)\n", receipt.App)
	} else {
		_, _ = fmt.Fprintf(osStdout, "Auth:            URL/auth/v1 forwards to %s\n", receipt.AuthURL)
	}
	if receipt.PublishableKey != "" {
		_, _ = fmt.Fprintf(osStdout, "supabase-js:     createClient('%s', '%s')\n", receipt.URL, receipt.PublishableKey)
	}
	if receipt.Parked {
		_, _ = fmt.Fprintln(osStdout, dataAPIParkedSettingsNote)
	}
	if restartErr != nil {
		return printErr("Client settings stored; fresh restart failed", restartErr)
	}
	if receipt.Changed && !receipt.Restarted && !receipt.Parked {
		_, _ = fmt.Fprintf(osStdout, "Run gregale data-api refresh %s to apply the change.\n", receipt.App)
	}
	return 0
}

// dataAPIAppURL is the URL clients use: the canonical one, else the app's.
func dataAPIAppURL(app api.AppResponse) string {
	if app.CanonicalURL != "" {
		return app.CanonicalURL
	}
	return app.URL
}
