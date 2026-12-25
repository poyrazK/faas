// commands_ai_dev.go — `gregale ai dev` (ADR-20261217191000): expiring AI
// gateway credentials for a laptop or CI job, scoped to one app, integration,
// environment, model list and budget, and the fixture suites a CI job checks.

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/aidev"
	"github.com/onebox-faas/faas/pkg/api"
)

const aiDevUsage = "usage: gregale ai dev status --app <slug>\n" +
	"       gregale ai dev issue --app <slug> --name <name> --integration <id> --model <model>... --budget <USD> " +
	"[--environment <development|production|preview>] [--hours <n>] [--approve-preview] [--token-out <private-file>]\n" +
	"       gregale ai dev revoke <credential-id> --app <slug>\n" +
	"       gregale ai dev approve --app <slug> --suite <name> --version <n> (--file <path> | --digest <sha256>)\n" +
	"       gregale ai dev check --app <slug> --suite <name> --version <n> (--file <path> | --digest <sha256>)"

// aiDevEnvironmentHeader is the header a development credential's calls name
// their environment with.
const aiDevEnvironmentHeader = "X-Gregale-AI-Environment"

// aiDevPositionals is how many positional arguments each verb takes.
var aiDevPositionals = map[string]int{"status": 0, "issue": 0, "revoke": 1, "approve": 0, "check": 0}

type aiDevFlags struct {
	name, integration, environment, budget, tokenOut *string
	suite, digest, file                              *string
	hours, version                                   *int
	approvePreview                                   *bool
	models                                           stringListFlag
}

func cmdAIDev(args []string) int {
	if len(args) == 0 {
		return printErr("Invalid ai dev arguments", errors.New(aiDevUsage))
	}
	verb := args[0]
	fs := newFlagSet("ai dev "+verb, flag.ContinueOnError)
	slug := fs.String("app", "", "the app the credential acts as (required)")
	flags := &aiDevFlags{
		name:           fs.String("name", "", "issue: credential name, lowercase letters, digits and hyphens"),
		integration:    fs.String("integration", "", "issue: the AI integration, bound to the app, the credential may call"),
		environment:    fs.String("environment", "development", "issue: development, production or preview"),
		budget:         fs.String("budget", "", "issue: the most the credential may spend, in US dollars (at most 10)"),
		hours:          fs.Int("hours", 1, "issue: lifetime, 1 to 168 hours (24 for a preview)"),
		approvePreview: fs.Bool("approve-preview", false, "issue: approve live AI calls from this preview app"),
		tokenOut:       fs.String("token-out", "", "issue: write the credential to this new private file instead of printing it"),
		suite:          fs.String("suite", "", "approve, check: the fixture suite's name"),
		version:        fs.Int("version", 0, "approve, check: the suite version"),
		digest:         fs.String("digest", "", "approve, check: the SHA-256 of the fixture file, in hex"),
		file:           fs.String("file", "", "approve, check: the fixture file to take the SHA-256 of"),
	}
	fs.Var(&flags.models, "model", "issue: a model the credential may call (repeat, at most 8)")
	want, known := aiDevPositionals[verb]
	if err := parseInterspersed(fs, args[1:]); err != nil || !known || *slug == "" || fs.NArg() != want {
		return printErr("Invalid ai dev arguments", errors.New(aiDevUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "status":
		raw, err := client.GetAIDevelopment(ctx, *slug)
		return aiPilotOut(raw, err, "Could not read AI development status", printAIDevStatus)
	case "issue":
		return cmdAIDevIssue(ctx, client, *slug, flags)
	case "revoke":
		return cmdAIDevRevoke(ctx, client, *slug, fs.Arg(0))
	}
	return cmdAIDevSuite(ctx, client, *slug, verb, flags)
}

func cmdAIDevRevoke(ctx context.Context, client *api.Client, slug, id string) int {
	if err := client.RevokeAIDevelopmentToken(ctx, slug, id); err != nil {
		return printErr("Could not revoke the credential", err)
	}
	_, _ = fmt.Fprintf(osStdout, "Development credential %s revoked\n", id)
	return 0
}

// cmdAIDevIssue creates a credential. Its secret is shown once: printed, or
// written to --token-out and left out of the output.
func cmdAIDevIssue(ctx context.Context, client *api.Client, slug string, flags *aiDevFlags) int {
	request := aidev.Issue{Name: *flags.name, IntegrationID: *flags.integration, Environment: *flags.environment, Models: flags.models,
		Hours: *flags.hours, PreviewApproved: *flags.approvePreview}
	if *flags.budget == "" {
		return printErr("Invalid credential", errors.New("--budget is required: the most the credential may spend, in US dollars"))
	}
	var err error
	if request.Budget, err = parseUSDMillicents(*flags.budget); err != nil {
		return printErr("Invalid credential", fmt.Errorf("--budget: %w", err))
	}
	if !request.Valid(false) {
		return printErr("Invalid credential", errors.New("--name is lowercase letters, digits and hyphens; --integration is an ID; 1 to 8 distinct --model; "+
			"--budget above 0 and at most USD 10; --hours 1 to 168; --environment preview needs --approve-preview and at most 24 hours"))
	}
	body, err := json.Marshal(request)
	if err != nil {
		return printErr("Could not issue the credential", err)
	}
	raw, err := client.IssueAIDevelopmentToken(ctx, slug, body)
	if err != nil {
		return printErr("Could not issue the credential", err)
	}
	var issued struct {
		AccessToken aidev.Token `json:"access_token"`
		Secret      string      `json:"token,omitempty"`
	}
	if err := json.Unmarshal(raw, &issued); err != nil || issued.Secret == "" {
		return printErr("Could not issue the credential", errors.New("the response carried no credential"))
	}
	if *flags.tokenOut != "" {
		if err := writeNewPrivateFile(*flags.tokenOut, issued.Secret); err != nil {
			// The credential exists but its secret is lost: revoke it.
			if revokeErr := client.RevokeAIDevelopmentToken(ctx, slug, issued.AccessToken.ID); revokeErr != nil {
				return printErr("Could not store the credential, and revoking it failed", fmt.Errorf(
					"%w; revoke it with: gregale ai dev revoke %s --app %s (revoke failed: %s)", err, issued.AccessToken.ID, slug, revokeErr.Error()))
			}
			return printErr("Could not store the credential; it was revoked", err)
		}
		issued.Secret = ""
	}
	if jsonOutput {
		return jsonOut(writeJSON(issued))
	}
	printAIDevIssued(slug, issued.AccessToken, issued.Secret, *flags.tokenOut)
	return 0
}

// writeNewPrivateFile writes a secret to a file only its owner can read. It
// refuses to replace an existing file, and removes the file it created when
// the write fails so no partial secret is left behind.
func writeNewPrivateFile(path, secret string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the operator names the file
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := file.WriteString(secret + "\n"); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func printAIDevIssued(slug string, token aidev.Token, secret, tokenOut string) {
	_, _ = fmt.Fprintf(osStdout, "Development credential %s (%s) for %s: %s, models %s, budget %s, expires %s\n", token.Name, token.ID, slug,
		token.Environment, strings.Join(token.Models, ","), financialMoney(token.Budget), token.Expires.UTC().Format(time.RFC3339))
	if secret != "" {
		_, _ = fmt.Fprintln(osStdout, secret)
		_, _ = fmt.Fprintln(osStderr, "Store it now; it is not shown again.")
	} else {
		_, _ = fmt.Fprintf(osStdout, "Written to %s\n", tokenOut)
	}
	_, _ = fmt.Fprintf(osStderr, "Use it as your SDK's API key with the base URL https://<AI gateway host>/i/%s, the header %s: %s "+
		"and an explicit output limit on every call.\n", token.IntegrationID, aiDevEnvironmentHeader, token.Environment)
}

// aiFixtureSuite names a fixture suite version by its file's SHA-256, taken
// from the file or given as a digest.
func aiFixtureSuite(name string, version int, file, digest string) (aidev.Suite, error) {
	suite := aidev.Suite{Name: name, Version: version, Digest: strings.ToLower(digest)}
	if (file == "") == (digest == "") {
		return suite, errors.New("give the fixture file or its SHA-256, not both")
	}
	if file != "" {
		content, err := os.ReadFile(file) // #nosec G304 -- the operator names the file
		if err != nil {
			return suite, fmt.Errorf("read the fixture file: %w", err)
		}
		sum := sha256.Sum256(content)
		suite.Digest = hex.EncodeToString(sum[:])
	}
	if !suite.Valid() {
		return suite, errors.New("the suite name is lowercase letters, digits and hyphens, the version is 1 or more and the digest is 64 hex characters")
	}
	return suite, nil
}

// cmdAIDevSuite approves a reviewed fixture suite version by its digest, or
// checks that a file is still the approved version.
func cmdAIDevSuite(ctx context.Context, client *api.Client, slug, verb string, flags *aiDevFlags) int {
	suite, err := aiFixtureSuite(*flags.suite, *flags.version, *flags.file, *flags.digest)
	if err != nil {
		return printErr("Invalid suite", err)
	}
	body, err := json.Marshal(suite)
	if err != nil {
		return printErr("Could not "+verb+" the suite", err)
	}
	send, done := client.VerifyAIDevelopmentSuite, "matches the approved version"
	if verb == "approve" {
		send, done = client.ApproveAIDevelopmentSuite, "approved"
	}
	raw, err := send(ctx, slug, body)
	return aiPilotOut(raw, err, "Could not "+verb+" the suite", func(v aidev.Suite) {
		_, _ = fmt.Fprintf(osStdout, "Suite %s version %d %s (SHA-256 %s)\n", v.Name, v.Version, done, v.Digest)
	})
}

func printAIDevStatus(status aidev.Overview) {
	if status.Pilot {
		_, _ = fmt.Fprintf(osStdout, "Free pilot: %d of %d calls used, %s of %s spent\n", status.PilotCalls, aidev.PilotCalls,
			financialMoney(status.PilotCost), financialMoney(aidev.PilotBudget))
	}
	if len(status.Tokens) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no development credentials)")
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tSTATE\tENVIRONMENT\tMODELS\tUSED\tBUDGET\tCALLS\tEXPIRES")
	for _, token := range status.Tokens {
		state := "live"
		switch {
		case token.Revoked != nil:
			state = "revoked"
		case !token.Expires.After(time.Now()):
			state = "expired"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", token.ID, token.Name, state, token.Environment, strings.Join(token.Models, ","),
			financialMoney(token.Used), financialMoney(token.Budget), token.Calls, token.Expires.UTC().Format(time.RFC3339))
	}
	_ = tw.Flush()
}
