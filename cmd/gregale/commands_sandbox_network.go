package main

// `gregale sandbox session network <id>` changes a running session's domain
// rules and brokered credentials (ADR-20261210094342): --allow/--deny (or
// --clear-rules) replace the session's rules whole, --credential and
// --credential-value (or --clear-credentials) replace its credentials whole;
// what no flag names is kept.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxSessionNetworkUsage = "usage: gregale sandbox session network update <id> [--policy NAME|none] [--allow RULE]... [--deny RULE]... [--report-only] [--clear-rules] [--credential ENV=GROUP/KEY@HOSTS]... [--credential-value ENV@HOSTS]... [--npm-credential GROUP/KEY[@HOST]]... [--model INTEGRATION_ID=GROUP/KEY]... [--credentials-file FILE] [--clear-credentials] [--upload-limit SIZE|none]"

// sandboxNetworkRequest builds the change the flags ask for; ok is false
// when they ask for none or contradict each other.
func sandboxNetworkRequest(policy string, allow, deny []string, reportOnly, clearRules bool, creds []api.SandboxCredential, clearCreds bool, uploadLimit string) (api.UpdateSandboxNetworkRequest, string) {
	var req api.UpdateSandboxNetworkRequest
	switch {
	case clearRules && (len(allow) > 0 || len(deny) > 0):
		return req, "--clear-rules cannot be combined with --allow or --deny"
	case reportOnly && len(allow)+len(deny) == 0:
		return req, "--report-only needs --allow or --deny, the rules to report on"
	case clearCreds && len(creds) > 0:
		return req, "--clear-credentials cannot be combined with --credential or --credential-value"
	}
	if policy != "" || clearRules || len(allow) > 0 || len(deny) > 0 {
		req.Network = &api.SandboxNetwork{Policy: policy, Allow: allow, Deny: deny}
		if reportOnly {
			req.Network.Enforcement = api.SandboxEnforcementReport
		}
	}
	if clearCreds || len(creds) > 0 {
		c := creds
		if c == nil {
			c = []api.SandboxCredential{}
		}
		req.Credentials = &c
	}
	if uploadLimit != "" {
		mb := 0
		if uploadLimit != "none" {
			var err error
			if mb, err = sandboxUploadLimitFlag(uploadLimit); err != nil {
				return req, err.Error()
			}
		}
		req.UploadLimitMB = &mb
	}
	if req.Network == nil && req.Credentials == nil && req.UploadLimitMB == nil {
		return req, "give --policy, --allow, --deny, --clear-rules, --upload-limit, a credential flag or --clear-credentials"
	}
	return req, ""
}

func cmdSandboxSessionNetwork(args []string) int {
	flags, positional := splitArgsForFlags(args, "report-only", "clear-rules", "clear-credentials")
	fs := newFlagSet("sandbox session network", flag.ContinueOnError)
	var allow, deny, credentialArgs, credentialValueArgs multiFlag
	fs.Var(&allow, "allow", "allow a rule: a domain, domain:port, or a public range with an optional :port (repeatable); the rules replace the session's")
	fs.Var(&deny, "deny", "deny a domain or a public range on every port (repeatable); the rules replace the session's")
	policy := fs.String("policy", "", "use this network policy, or none to take the session off its policy; the session's own rules go unless --allow or --deny give them again")
	reportOnly := fs.Bool("report-only", false, "do not enforce --allow and --deny: the traffic log marks what they would have refused; the account's policy stays enforced")
	clearRules := fs.Bool("clear-rules", false, "drop the session's own rules, keeping the account's policy and its network policy")
	fs.Var(&credentialArgs, "credential", "broker a secret group value: ENV=GROUP/KEY@HOST[,HOST] (repeatable); replaces the session's credentials")
	fs.Var(&credentialValueArgs, "credential-value", "broker the local variable ENV's value: ENV@HOST[,HOST] (repeatable); replaces the session's credentials")
	var npmCredentialArgs, modelArgs multiFlag
	fs.Var(&npmCredentialArgs, "npm-credential", "npm installs private packages with this secret group token: GROUP/KEY[@REGISTRY_HOST] (repeatable)")
	fs.Var(&modelArgs, "model", "give the session an AI gateway integration: INTEGRATION_ID=GROUP/KEY, an access token's secret (repeatable)")
	credentialsFile := fs.String("credentials-file", "", "credentials as a JSON array, with request rules and forwards; - is stdin")
	clearCreds := fs.Bool("clear-credentials", false, "remove every brokered credential")
	uploadLimit := fs.String("upload-limit", "", sandboxUploadLimitShort+"; none lifts the session's own limit")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 {
		PrintUsage(os.Stderr, sandboxSessionNetworkUsage, "sandbox-sessions")
		return 1
	}
	var creds []api.SandboxCredential
	if len(credentialArgs) > 0 || len(credentialValueArgs) > 0 {
		var err error
		if creds, err = sandboxCredentialFlags(credentialArgs, credentialValueArgs, lookupEnv); err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
	}
	extra, err := sandboxExtraCredentials(npmCredentialArgs, modelArgs, *credentialsFile, os.Stdin)
	if err == nil {
		creds, err = allSandboxCredentials(creds, extra)
	}
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	req, problem := sandboxNetworkRequest(*policy, allow, deny, *reportOnly, *clearRules, creds, *clearCreds, *uploadLimit)
	if problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		PrintUsage(os.Stderr, sandboxSessionNetworkUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.UpdateSandboxNetwork(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not change the sandbox session's network", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	when := "now"
	if out.Applied == api.SandboxNetworkAppliedNextStart {
		when = "when it next starts"
	}
	PrintOK(osStdout, "Sandbox session %s network revision %d applies %s", out.SandboxID, out.Revision, when)
	if out.Network.Policy != "" {
		_, _ = fmt.Fprintf(osStdout, "  policy %s\n", out.Network.Policy)
	}
	printSandboxRules("  ", out.Network.Allow, out.Network.Deny)
	if text := sandboxUploadText(out.Network); text != "" {
		_, _ = fmt.Fprintf(osStdout, "  upload %s\n", text)
	}
	if r := out.Network.Reported; r != nil {
		_, _ = fmt.Fprintln(osStdout, "  reported, not enforced:")
		printSandboxRules("    ", r.Allow, r.Deny)
	}
	printSandboxCredentials(out.Credentials)
	return 0
}

func printSandboxRules(indent string, allow, deny []string) {
	if len(allow) > 0 {
		_, _ = fmt.Fprintf(osStdout, "%sallow %s\n", indent, strings.Join(allow, ", "))
	}
	if len(deny) > 0 {
		_, _ = fmt.Fprintf(osStdout, "%sdeny  %s\n", indent, strings.Join(deny, ", "))
	}
}
