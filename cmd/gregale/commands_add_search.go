package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
)

func searchCLI() bool { return strings.TrimSpace(os.Getenv("GREGALE_EXPERIMENTAL_WEB_SEARCH")) == "1" }

func searchSubcommand() cliSub {
	return cliSub{Name: "search", Short: "Create an agent web search integration", Flags: []cliFlag{
		{Name: "provider", Short: "search adapter", Value: "PROVIDER", Req: true, ClosedSet: []string{"brave", "tavily", "exa", "searxng", "custom"}},
		{Name: "name", Short: "optional integration name suffix", Value: "NAME"},
		{Name: "endpoint", Short: "public HTTPS origin for SearXNG or custom search", Value: "URL"},
		{Name: "daily-limit", Short: "requests per integration per UTC day", Value: "N"},
		{Name: "key-stdin", Short: "read the provider key from stdin"},
		{Name: "key-env", Short: "read the provider key from this variable", Value: "NAME"},
		{Name: "key-file", Short: "read the key from this file", Value: "PATH"},
	}, Examples: []string{"gregale add search --provider brave --key-stdin", "gregale add search --provider searxng --endpoint https://search.example.com"}}
}

type searchSetup struct {
	provider, endpoint, name, keyEnv, keyFile string
	keyStdin                                  bool
	daily                                     int64
}

func cmdAddSearch(args []string) int {
	var s searchSetup
	fs := newFlagSet("add search", flag.ContinueOnError)
	fs.StringVar(&s.provider, "provider", "", "brave, tavily, exa, searxng or custom")
	fs.StringVar(&s.name, "name", "", "optional integration name suffix")
	fs.StringVar(&s.endpoint, "endpoint", "", "public HTTPS origin for SearXNG or custom search")
	fs.StringVar(&s.keyEnv, "key-env", "", "provider key environment variable")
	fs.StringVar(&s.keyFile, "key-file", "", "provider key file")
	fs.BoolVar(&s.keyStdin, "key-stdin", false, "read the provider key from stdin")
	fs.Int64Var(&s.daily, "daily-limit", api.AgentSearchDefaultDailyLimit, "integration requests per UTC day")
	if parseInterspersed(fs, args) != nil || fs.NArg() != 0 {
		return printErr("Invalid arguments", errors.New("usage: gregale add search --provider PROVIDER [--endpoint URL] [--key-stdin]"))
	}
	req, key, err := s.prepare()
	if err != nil {
		return printErr("Invalid search configuration", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	binding, err := s.apply(context.Background(), client, req, key)
	if err != nil {
		return printErr("Search setup failed", err)
	}
	raw, err := json.Marshal(agentsearch.Web{Search: &agentsearch.Policy{Binding: binding}})
	if err != nil {
		return printErr("Encode search binding", err)
	}
	policy := api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebSearch, Mode: api.AgentCapabilityAllow}}, Web: raw}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	_, _ = fmt.Fprintf(osStdout, "Search integration %s (%s) is ready. Set capability_policy on a new agent version to\n", req.Name, binding.IntegrationID)
	return jsonOut(writeJSON(policy))
}

func (s searchSetup) prepare() (api.CreateOutboundIntegrationRequest, string, error) {
	var req api.CreateOutboundIntegrationRequest
	origin, path, err := agentsearch.Route(s.provider, s.endpoint)
	if err != nil {
		return req, "", err
	}
	if s.daily < 1 || s.daily > api.MaxOutboundRequestsPerDay {
		return req, "", errors.New("invalid --daily-limit")
	}
	if s.keyStdin && (s.keyEnv != "" || s.keyFile != "") || s.keyEnv != "" && s.keyFile != "" {
		return req, "", errors.New("use only one key source")
	}
	name := "search-" + s.provider
	if s.name != "" {
		if !addBucketNameRE.MatchString(s.name) || strings.HasSuffix(s.name, "-") {
			return req, "", errors.New("invalid --name suffix")
		}
		name += "-" + s.name
		if len(name) > 63 {
			return req, "", errors.New("integration name including the search provider prefix exceeds 63 characters")
		}
	}
	defaultEnv := map[string]string{agentsearch.Brave: "BRAVE_API_KEY", agentsearch.Tavily: "TAVILY_API_KEY", agentsearch.Exa: "EXA_API_KEY"}[s.provider]
	key, err := readAIProviderKey(s.provider, defaultEnv, s.keyEnv, s.keyStdin, s.keyFile, s.provider == agentsearch.SearXNG && s.keyFile == "" && !s.keyStdin && s.keyEnv == "")
	if err != nil {
		return req, "", err
	}
	if key != "" {
		key = strings.TrimPrefix(key, "Bearer ")
		if key == "" || strings.IndexFunc(key, func(c rune) bool { return c < 33 || c > 126 }) >= 0 {
			return req, "", errors.New("invalid search key")
		}
		key = "Bearer " + key
	}
	req = api.CreateOutboundIntegrationRequest{Name: name, Origin: origin, AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{path}, DailyRequestLimit: &s.daily}
	return req, key, nil
}

// Re-running after a partial create can install a missing key. Never rotate
// an existing key implicitly or reuse an integration with a different origin.
func (s searchSetup) apply(ctx context.Context, c *api.Client, req api.CreateOutboundIntegrationRequest, key string) (agentsearch.Binding, error) {
	b := agentsearch.Binding{Provider: s.provider, Anonymous: key == ""}
	offers, err := c.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return b, fmt.Errorf("list integrations: %w", err)
	}
	var offer api.OutboundIntegrationOffer
	for _, o := range offers.Items {
		if o.Name == req.Name {
			offer = o
			break
		}
	}
	if offer.ID == "" {
		offer, err = c.CreateOutboundIntegration(ctx, req)
		if err != nil {
			return b, fmt.Errorf("create search integration: %w", err)
		}
	}
	id, err := uuid.Parse(offer.ID)
	if err != nil || id == uuid.Nil || id.String() != offer.ID || offer.Name != req.Name || !offer.Enabled || offer.OwnerKind != "customer" ||
		offer.CredentialSource != "customer_sealed" || offer.AIProvider != "" || offer.Origin != req.Origin || offer.DailyRequestLimit == nil || *offer.DailyRequestLimit != s.daily ||
		!b.Match(offer.Name, offer.Origin, offer.AllowedMethods, offer.AllowedPathPrefixes) || b.Anonymous && offer.CredentialConfigured {
		return b, errors.New("integration does not match this search setup, use a different --name")
	}
	b.IntegrationID = offer.ID
	if key != "" && (!offer.CredentialConfigured || s.keyStdin || s.keyFile != "" || s.keyEnv != "") {
		if err := c.PutOutboundCredential(ctx, offer.ID, key); err != nil {
			return b, errors.New("credential could not be stored, rerun with the same name to finish setup")
		}
	}
	return b, nil
}
