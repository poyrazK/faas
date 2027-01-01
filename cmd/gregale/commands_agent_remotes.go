package main

// `gregale agent remote` (ADR-20261218143724 slice 5c): an organization's
// allowances for outside A2A agents, which its hosted agents reach with
// gregale_handoff agent "a2a:<name>".
import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentRemotesUsage = "usage: gregale agent remote create <name> --org SLUG --card-url URL --estimate USD [--approval first|always|never] [--auth none|api_key|bearer|oauth_client_credentials] [--auth-header NAME] [--client-id ID] [--token-url URL] [--scopes S] [--credential-stdin | --credential-secret GROUP/KEY] | list --org SLUG | update <id> --org SLUG [--approval …] [--estimate USD] [--accept-card] [--auth … --credential-stdin | --credential-secret GROUP/KEY] | revoke <id> --org SLUG"

type agentRemoteFlags struct {
	org, cardURL, approval, estimate, auth, authHeader, clientID, tokenURL, scopes, credentialSecret *string
	credentialStdin, acceptCard                                                                      *bool
}

func newAgentRemoteFlags(fs *flag.FlagSet) agentRemoteFlags {
	return agentRemoteFlags{
		org:              fs.String("org", "", "organization slug"),
		cardURL:          fs.String("card-url", "", "the outside agent's card URL, or its https origin"),
		approval:         fs.String("approval", "", "when a person approves tasks: first (default), always or never"),
		estimate:         fs.String("estimate", "", "expected USD cost of one task outside Gregale (required on create; may be 0)"),
		auth:             fs.String("auth", "", "none, api_key, bearer or oauth_client_credentials (default: what the card offers)"),
		authHeader:       fs.String("auth-header", "", "header for an API key, when the card names none"),
		clientID:         fs.String("client-id", "", "OAuth client ID for oauth_client_credentials"),
		tokenURL:         fs.String("token-url", "", "OAuth token URL, when the card names none"),
		scopes:           fs.String("scopes", "", "OAuth scopes, space-separated"),
		credentialStdin:  fs.Bool("credential-stdin", false, "read the API key, token or client secret from stdin"),
		credentialSecret: fs.String("credential-secret", "", "send the organization's secret group value GROUP/KEY instead; read for each call, never stored here"),
		acceptCard:       fs.Bool("accept-card", false, "pin the agent's current card again (update)"),
	}
}

func (f agentRemoteFlags) authRequest() (api.AgentA2ARemoteAuth, error) {
	a := api.AgentA2ARemoteAuth{AuthScheme: *f.auth, AuthHeader: *f.authHeader, ClientID: *f.clientID, TokenURL: *f.tokenURL, Scopes: *f.scopes}
	if *f.credentialStdin {
		value, err := readCredentialLine(osStdin)
		if err != nil || value == "" {
			return a, fmt.Errorf("stdin must hold the credential on one line")
		}
		a.Credential = value
	}
	if *f.credentialSecret != "" {
		group, key, ok := strings.Cut(*f.credentialSecret, "/")
		if !ok || group == "" || key == "" || *f.credentialStdin {
			return a, fmt.Errorf("--credential-secret takes GROUP/KEY and replaces --credential-stdin")
		}
		a.CredentialSecret = &api.AgentA2ACredentialSecret{Group: group, Key: key}
	}
	return a, nil
}

func (f agentRemoteFlags) estimateCents() (*int64, bool) {
	if *f.estimate == "" {
		return nil, true
	}
	cents, err := parseUSDCents(*f.estimate)
	if err != nil || cents > api.AgentA2AEstimateMaxCents {
		_, _ = fmt.Fprintf(os.Stderr, "--estimate takes a dollar amount from 0 to %s, such as 0 or 0.25\n", dollars(api.AgentA2AEstimateMaxCents))
		return nil, false
	}
	return &cents, true
}

func cmdAgentRemotes(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentRemotesUsage, "agents")
		return 1
	}
	verb := args[0]
	fs := newFlagSet("agent remote "+verb, flag.ContinueOnError)
	f := newAgentRemoteFlags(fs)
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	wantArgs := map[string]int{"create": 1, "list": 0, "update": 1, "revoke": 1}
	n, ok := wantArgs[verb]
	if ok && *f.org == "" {
		return printAgentOrgRequired("remote", verb)
	}
	if !ok || fs.NArg() != n || *f.org == "" || verb == "create" && (*f.cardURL == "" || *f.estimate == "") {
		PrintUsage(os.Stderr, agentRemotesUsage, "agents")
		return 1
	}
	estimate, ok := f.estimateCents()
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	items, code := runAgentRemoteVerb(client, verb, fs.Arg(0), f, estimate, fs)
	if code != 0 {
		return code
	}
	return printAgentRemotes(verb, items)
}

func runAgentRemoteVerb(client *api.Client, verb, arg string, f agentRemoteFlags, estimate *int64, fs *flag.FlagSet) ([]api.AgentA2ARemote, int) {
	ctx := context.Background()
	switch verb {
	case "create":
		auth, err := f.authRequest()
		if err != nil {
			return nil, printErr("Could not read the credential", err)
		}
		r, err := client.CreateAgentA2ARemote(ctx, *f.org, api.CreateAgentA2ARemoteRequest{Name: arg, CardURL: *f.cardURL, Approval: *f.approval,
			EstimateCents: estimate, AgentA2ARemoteAuth: auth})
		if err != nil {
			return nil, printErr("Could not allow the outside agent", err)
		}
		return []api.AgentA2ARemote{r}, 0
	case "update":
		req := api.UpdateAgentA2ARemoteRequest{EstimateCents: estimate, AcceptCard: *f.acceptCard}
		if flagWasSet(fs, "approval") {
			req.Approval = f.approval
		}
		if flagWasSet(fs, "auth") || *f.credentialStdin || *f.credentialSecret != "" {
			auth, err := f.authRequest()
			if err != nil {
				return nil, printErr("Could not read the credential", err)
			}
			req.Auth = &auth
		}
		r, err := client.UpdateAgentA2ARemote(ctx, *f.org, arg, req)
		if err != nil {
			return nil, printErr("Could not update the outside agent", err)
		}
		return []api.AgentA2ARemote{r}, 0
	case "list":
		out, err := client.ListAgentA2ARemotes(ctx, *f.org)
		if err != nil {
			return nil, printErr("Could not list the organization's outside agents", err)
		}
		return out.Items, 0
	}
	r, err := client.RevokeAgentA2ARemote(ctx, *f.org, arg)
	if err != nil {
		return nil, printErr("Could not revoke the outside agent", err)
	}
	return []api.AgentA2ARemote{r}, 0
}

func printAgentRemotes(verb string, items []api.AgentA2ARemote) int {
	if jsonOutput {
		if verb == "list" {
			return jsonOut(writeJSON(api.AgentA2ARemoteList{Items: items}))
		}
		return jsonOut(writeJSON(items[0]))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No outside agents.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tCARD\tAUTH\tAPPROVAL\tESTIMATE\tSTATE")
	for _, r := range items {
		state := revokedState(r.RevokedAt.IsZero())
		if r.ChangedDigest != "" && r.RevokedAt.IsZero() {
			state = "card changed: run update --accept-card"
		}
		_, _ = fmt.Fprintf(tw, "%s\ta2a:%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Name, r.CardURL, r.AuthScheme, r.Approval, dollars(r.EstimateCents), state)
	}
	return jsonOut(tw.Flush())
}
