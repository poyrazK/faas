package main

// `gregale sandbox session network <id>` changes a running session's domain
// rules, request rules and brokered credentials (ADR-20261210094342): --allow/--deny (or
// --clear-rules) replace the session's rules whole, --credential and
// --credential-value (or --clear-credentials) replace its credentials whole;
// what no flag names is kept.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxSessionNetworkUsage = "usage: gregale sandbox session network update <id> [--allow RULE]... [--deny RULE]... [--clear-rules] [--network-rules FILE | --clear-network-rules] [--credential ENV=GROUP/KEY@HOSTS]... [--credential-value ENV@HOSTS]... [--clear-credentials]"

// sandboxNetworkRequest builds the change the flags ask for; ok is false
// when they ask for none or contradict each other.
func sandboxNetworkRequest(allow, deny []string, clearRules bool, creds []api.SandboxCredential, clearCreds bool,
	rules []api.SandboxRequestRule) (api.UpdateSandboxNetworkRequest, string) {
	var req api.UpdateSandboxNetworkRequest
	switch {
	case clearRules && (len(allow) > 0 || len(deny) > 0):
		return req, "--clear-rules cannot be combined with --allow or --deny"
	case clearRules && rules != nil:
		// Beside request rules, absent domain rules are kept.
		return req, "change --clear-rules and the network rules in two commands"
	case clearCreds && len(creds) > 0:
		return req, "--clear-credentials cannot be combined with --credential or --credential-value"
	}
	if clearRules || len(allow) > 0 || len(deny) > 0 {
		req.Network = &api.SandboxNetwork{Allow: allow, Deny: deny}
	}
	if rules != nil {
		if req.Network == nil {
			req.Network = &api.SandboxNetwork{}
		}
		req.Network.RequestRules = rules
	}
	if clearCreds || len(creds) > 0 {
		c := creds
		if c == nil {
			c = []api.SandboxCredential{}
		}
		req.Credentials = &c
	}
	if req.Network == nil && req.Credentials == nil {
		return req, "give --allow, --deny, --clear-rules, --network-rules, --clear-network-rules, --credential, --credential-value or --clear-credentials"
	}
	return req, ""
}

func cmdSandboxSessionNetwork(args []string) int {
	flags, positional := splitArgsForFlags(args, "clear-rules", "clear-network-rules", "clear-credentials")
	fs := newFlagSet("sandbox session network", flag.ContinueOnError)
	var allow, deny, credentialArgs, credentialValueArgs multiFlag
	fs.Var(&allow, "allow", "allow a rule: a domain, domain:port, or a public range with an optional :port (repeatable); the rules replace the session's")
	fs.Var(&deny, "deny", "deny a domain or a public range on every port (repeatable); the rules replace the session's")
	clearRules := fs.Bool("clear-rules", false, "drop the session's own rules, keeping the account's policy")
	rulesFile := fs.String("network-rules", "", "request rules for named hosts: a JSON file, - for stdin; they replace the session's")
	clearNetworkRules := fs.Bool("clear-network-rules", false, "remove every request rule")
	fs.Var(&credentialArgs, "credential", "broker a secret group value: ENV=GROUP/KEY@HOST[,HOST] (repeatable); replaces the session's credentials")
	fs.Var(&credentialValueArgs, "credential-value", "broker the local variable ENV's value: ENV@HOST[,HOST] (repeatable); replaces the session's credentials")
	clearCreds := fs.Bool("clear-credentials", false, "remove every brokered credential")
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
	if *clearNetworkRules && *rulesFile != "" {
		printCommandValidation(os.Stderr, "--clear-network-rules cannot be combined with --network-rules\n")
		return 1
	}
	rules, err := sandboxNetworkRulesInput(*rulesFile, os.Stdin)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if *clearNetworkRules {
		rules = []api.SandboxRequestRule{}
	}
	req, problem := sandboxNetworkRequest(allow, deny, *clearRules, creds, *clearCreds, rules)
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
	if len(out.Network.Allow) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  allow %s\n", strings.Join(out.Network.Allow, ", "))
	}
	if len(out.Network.Deny) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  deny  %s\n", strings.Join(out.Network.Deny, ", "))
	}
	if n := len(out.Network.RequestRules); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "  request rules %d\n", n)
	}
	printSandboxCredentials(out.Credentials)
	return 0
}

// sandboxNetworkRulesInput reads network.request_rules (ADR-20261226014200)
// from file, a JSON list, or stdin for "-"; nil without a file.
func sandboxNetworkRulesInput(file string, stdin io.Reader) ([]api.SandboxRequestRule, error) {
	if file == "" {
		return nil, nil
	}
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, fmt.Errorf("--network-rules: %w", err)
		}
		defer func() { _ = f.Close() }()
		stdin = f
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, int64(2*api.SandboxRequestRulesMaxBytes+1)))
	if err != nil {
		return nil, fmt.Errorf("--network-rules: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	rules := []api.SandboxRequestRule{}
	if err := dec.Decode(&rules); err != nil {
		return nil, fmt.Errorf("--network-rules: %s must hold a JSON list of rules, such as "+
			`[{"hosts":["api.example.com"],"methods":["GET"],"action":"allow"},{"hosts":["api.example.com"],"action":"block"}]: %w`, file, err)
	}
	if len(rules) == 0 {
		return nil, errors.New("--network-rules: the list is empty")
	}
	return rules, nil
}
