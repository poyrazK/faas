package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const (
	agentPullUsage  = "usage: gregale agent pull [name] [--path DIR] [--app SLUG] [--force] [--json]"
	agentAdoptUsage = "usage: gregale agent adopt <name> --app SLUG [--json]"
)

type agentPullResult struct {
	Manifest string   `json:"manifest"`
	Agents   []string `json:"agents"`
	Files    []string `json:"files"`
}

// agentNames turns the IDs an agent made through the API stores into the
// names gregale.yaml uses.
type agentNames struct {
	integrations, buckets map[string]string
}

// cmdAgentPull writes agents made through the API into gregale.yaml
// (ADR-20261223120000 §7). It changes local files only.
func cmdAgentPull(args []string) int {
	fs := newFlagSet("agents pull", flag.ContinueOnError)
	dir := fs.String("path", ".", "directory with gregale.yaml")
	app := fs.String("app", "", "app whose buckets the agents deliver to")
	force := fs.Bool("force", false, "replace the agent's entry and its prompt file")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() > 1 {
		PrintUsage(os.Stderr, agentPullUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := pullAgents(context.Background(), client, *dir, fs.Arg(0), *app, *force)
	if err != nil {
		return printErr("Could not pull the agents", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	for _, file := range result.Files {
		PrintOK(osStdout, "Wrote %s", terminalSafe(file))
	}
	_, _ = fmt.Fprintln(osStdout, "Nothing on Gregale changed. To let an app manage an agent, run `gregale agent adopt <name> --app <app>`, then deploy.")
	return 0
}

func pullAgents(ctx context.Context, client *Client, dir, name, app string, force bool) (agentPullResult, error) {
	var result agentPullResult
	agents, err := agentsToPull(ctx, client, name)
	if err != nil {
		return result, err
	}
	names, err := readAgentNames(ctx, client, agents, app)
	if err != nil {
		return result, err
	}
	edit, exists, err := manifestFileEdit(dir, "gregale agent pull edits gregale.yaml or gregale.yml; this project uses gregale.toml, which cannot declare agents")
	if err != nil {
		return result, err
	}
	configs := make([]gregalemanifest.AgentConfig, 0, len(agents))
	for _, agent := range agents {
		config, err := pulledAgent(agent, names)
		if err != nil {
			return result, fmt.Errorf("agent %s: %w", agent.Name, err)
		}
		configs = append(configs, config)
		result.Agents = append(result.Agents, agent.Name)
	}
	if edit.after, err = mergeManifestAgents(edit.before, configs, force); err != nil {
		return result, err
	}
	for _, config := range configs {
		if err := writeAgentPrompt(dir, config, force); err != nil {
			return result, err
		}
		result.Files = append(result.Files, config.Prompt)
	}
	if exists {
		err = applyStartFileEdit(dir, edit)
	} else {
		err = createDevSetupManifest(edit)
	}
	if err != nil {
		return result, fmt.Errorf("save gregale.yaml: %w", err)
	}
	result.Manifest = edit.path
	result.Files = append(result.Files, filepath.Base(edit.path))
	return result, nil
}

// agentsToPull reads the named agent, or every one no app manages.
func agentsToPull(ctx context.Context, client *Client, name string) ([]api.Agent, error) {
	if name != "" {
		agent, err := client.GetAgent(ctx, name)
		if err != nil {
			return nil, err
		}
		if agent.AppID != "" {
			return nil, fmt.Errorf("agent %q is already managed by the gregale.yaml of an app", name)
		}
		return []api.Agent{agent}, nil
	}
	var out []api.Agent
	for after := ""; ; {
		page, err := client.ListAgents(ctx, after)
		if err != nil {
			return nil, err
		}
		for _, listed := range page.Items {
			if listed.AppID != "" || api.PlatformAgent(listed.Name) {
				continue
			}
			agent, err := client.GetAgent(ctx, listed.Name)
			if err != nil {
				return nil, err
			}
			out = append(out, agent)
		}
		if after = page.NextAfter; after == "" {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the account has no agents made through the API")
	}
	return out, nil
}

func readAgentNames(ctx context.Context, client *Client, agents []api.Agent, app string) (agentNames, error) {
	names := agentNames{integrations: map[string]string{}, buckets: map[string]string{}}
	integrations := slices.ContainsFunc(agents, func(a api.Agent) bool {
		return a.Version != nil && (len(a.Version.Integrations) > 0 || a.Version.CapabilityPolicy != nil)
	})
	buckets := slices.ContainsFunc(agents, func(a api.Agent) bool {
		return a.Version != nil && slices.ContainsFunc(a.Version.Deliveries, func(d api.AgentDelivery) bool { return d.Bucket != "" })
	})
	if integrations {
		list, err := client.ListOutboundIntegrationOffers(ctx)
		if err != nil {
			return names, fmt.Errorf("read AI integrations: %w", err)
		}
		for _, i := range list.Items {
			names.integrations[i.ID] = i.Name
		}
	}
	if buckets {
		if app == "" {
			return names, errors.New("an agent delivers to a bucket; name the app that owns it with --app")
		}
		list, err := client.ListObjectBuckets(ctx, app)
		if err != nil {
			return names, fmt.Errorf("read buckets: %w", err)
		}
		for _, b := range list.Items {
			if b.Scope == "" || b.Scope == cmp.Or(list.DefaultScope, api.DefaultEnvScope) {
				names.buckets[b.ID] = b.Name
			}
		}
	}
	return names, nil
}

// pulledAgent is the gregale.yaml entry of an agent. It refuses a setting the
// file cannot express instead of dropping it.
func pulledAgent(agent api.Agent, names agentNames) (gregalemanifest.AgentConfig, error) {
	v := agent.Version
	if v == nil {
		return gregalemanifest.AgentConfig{}, errors.New("it has no version")
	}
	if v.Harness.Image != "" {
		return gregalemanifest.AgentConfig{}, errors.New("its image was built from another project; copy that folder and set harness.build")
	}
	out := gregalemanifest.AgentConfig{Name: agent.Name, Description: agent.Description, Prompt: path.Join("agents", agent.Name+".md"),
		Harness: gregalemanifest.AgentHarnessConfig{Preset: v.Harness.Preset, Run: v.Harness.Run, Models: v.Harness.Models},
		RAMMB:   v.RAMMB, Timeout: manifestSeconds(v.TimeoutSec), BudgetUSD: manifestUSD(v.AIBudgetMillicents),
		PauseDuringModelCalls: v.PauseDuringModelCalls, PromptText: v.PromptTemplate,
		RecordContent: v.RecordContent, KeepWorkspace: v.KeepWorkspace, LoopLimit: v.LoopLimit, Setup: gregalemanifest.NewAgentSetupConfig(v.Setup), Checkpoints: v.Checkpoints}
	if m := v.Memory; m != nil {
		out.Memory = &gregalemanifest.AgentMemoryConfig{Provider: m.Provider, Model: m.Model}
	}
	if s := v.Scoring; s != nil {
		out.Scoring = &gregalemanifest.AgentScoringConfig{Provider: s.Provider, Model: s.Model, Sample: s.Sample, MonthlyBudgetUSD: manifestUSD(s.MonthlyBudgetMillicents)}
		for _, c := range s.Criteria {
			out.Scoring.Criteria = append(out.Scoring.Criteria, gregalemanifest.AgentScoringCriterionConfig(c))
		}
	}
	if f := v.Fanout; f != nil {
		fanout, err := pulledFanout(*f)
		if err != nil {
			return out, err
		}
		out.Fanout = fanout
	}
	if len(v.ResultSchema) > 0 {
		if err := json.Unmarshal(v.ResultSchema, &out.ResultSchema); err != nil {
			return out, fmt.Errorf("its result_schema: %w", err)
		}
	}
	for provider, id := range v.Integrations {
		name, ok := names.integrations[id]
		if !ok {
			return out, fmt.Errorf("its %s integration %s no longer exists", provider, id)
		}
		if out.Models == nil {
			out.Models = map[string]string{}
		}
		out.Models[provider] = name
	}
	for _, d := range v.Deliveries {
		delivery := gregalemanifest.AgentDeliveryConfig{Type: d.Type, Field: d.Field, Prefix: d.Prefix}
		if d.Bucket != "" {
			name, ok := names.buckets[d.Bucket]
			if !ok {
				return out, fmt.Errorf("the app has no bucket %s, which the agent delivers to", d.Bucket)
			}
			delivery.Bucket = name
		}
		out.Deliver = append(out.Deliver, delivery)
	}
	checks, err := pullOutcomeChecks(v.OutcomeChecks)
	if err != nil {
		return out, err
	}
	out.OutcomeChecks = checks
	return out, pullPolicy(&out, v.CapabilityPolicy, names)
}

func pullOutcomeChecks(checks []api.AgentOutcomeCheck) ([]gregalemanifest.AgentOutcomeCheckConfig, error) {
	var out []gregalemanifest.AgentOutcomeCheckConfig
	for _, c := range checks {
		check := gregalemanifest.AgentOutcomeCheckConfig{Name: c.Name, Advisory: c.Advisory, Within: manifestSeconds(c.WithinSec)}
		if c.SQL != nil {
			check.SQL = &gregalemanifest.AgentSQLCheckConfig{Database: c.SQL.Database, Query: c.SQL.Query, Params: c.SQL.Params,
				Expect: gregalemanifest.AgentSQLExpectConfig(c.SQL.Expect)}
		}
		if c.Object != nil {
			check.Object = (*gregalemanifest.AgentObjectCheckConfig)(c.Object)
		}
		if h := c.HTTP; h != nil {
			check.HTTP = &gregalemanifest.AgentHTTPCheckConfig{Method: h.Method, Path: h.Path, Expect: gregalemanifest.AgentHTTPExpectConfig{
				Status: h.Expect.Status, Headers: h.Expect.Headers, BodyContains: h.Expect.BodyContains}}
			for pointer, raw := range h.Expect.JSON {
				var value any
				if err := json.Unmarshal(raw, &value); err != nil {
					return nil, fmt.Errorf("its outcome check %s cannot be read: %w", c.Name, err)
				}
				if check.HTTP.Expect.JSON == nil {
					check.HTTP.Expect.JSON = map[string]any{}
				}
				check.HTTP.Expect.JSON[pointer] = value
			}
		}
		out = append(out, check)
	}
	return out, nil
}

// pulledFanout is the fanout section of an agent version.
func pulledFanout(f api.AgentFanout) (*gregalemanifest.AgentFanoutConfig, error) {
	out := &gregalemanifest.AgentFanoutConfig{Count: f.Count, Variants: f.Variants, Test: f.Test, Pick: f.Pick, Retry: f.Retry,
		BudgetUSD: manifestUSD(f.AIBudgetMillicents)}
	for _, c := range f.Checks {
		check := gregalemanifest.AgentTestExpectConfig{Pointer: c.Pointer, Contains: c.Contains, Exists: c.Exists}
		if len(c.Equals) > 0 {
			if err := json.Unmarshal(c.Equals, &check.Equals); err != nil {
				return nil, fmt.Errorf("its fan-out check of %s cannot be read: %w", c.Pointer, err)
			}
			if check.Equals == nil {
				return nil, fmt.Errorf("its fan-out check that %s is null cannot be written to gregale.yaml", c.Pointer)
			}
		}
		out.Checks = append(out.Checks, check)
	}
	if j := f.Judge; j != nil {
		out.Judge = &gregalemanifest.AgentFanoutJudgeConfig{Preset: j.Preset, Instructions: j.Instructions}
	}
	return out, nil
}

func pullPolicy(out *gregalemanifest.AgentConfig, policy *api.AgentCapabilityPolicy, names agentNames) error {
	if policy == nil {
		return nil
	}
	out.TaintMode = policy.TaintMode
	if err := pullWebSearch(out, policy.Web, names); err != nil {
		return err
	}
	if err := pullConnections(out, policy.Connections(), names); err != nil {
		return err
	}
	if err := pullCallerTools(out, policy.CallerTools); err != nil {
		return err
	}
	for _, tool := range policy.Tools {
		if tool.Name != api.AgentCapabilityWebSearch && !slices.Contains(api.AgentCapabilityTools, tool.Name) {
			return fmt.Errorf("the tool %s cannot be written to gregale.yaml", tool.Name)
		}
		if policy.Approver(tool.Name) != api.AgentApproverSeller {
			return fmt.Errorf("the customer may approve %s, which cannot be written to gregale.yaml", tool.Name)
		}
		if out.Tools == nil {
			out.Tools = map[string]string{}
		}
		out.Tools[tool.Name] = tool.Mode
	}
	for _, tool := range policy.Sensitive {
		if policy.Lists(tool) {
			out.Sensitive = append(out.Sensitive, tool)
		}
	}
	if policy.Budgets != nil {
		out.ToolCalls = policy.Budgets.ToolCalls
	}
	out.SetPrivate(policy.Private)
	out.SetToolRules(policy.Rules, policy.Limits)
	return nil
}

func pullWebSearch(out *gregalemanifest.AgentConfig, raw json.RawMessage, names agentNames) error {
	if len(raw) == 0 {
		return nil
	}
	search, err := agentsearch.Parse(raw)
	if err != nil {
		return fmt.Errorf("its web search cannot be written to gregale.yaml: %w", err)
	}
	var providers []gregalemanifest.AgentSearchProviderConfig
	for _, b := range search.Bindings() {
		name, ok := names.integrations[b.IntegrationID]
		if !ok {
			return fmt.Errorf("its web search integration %s no longer exists", b.IntegrationID)
		}
		providers = append(providers, gregalemanifest.AgentSearchProviderConfig{Provider: b.Provider, Integration: name, Anonymous: b.Anonymous})
	}
	out.WebSearch = &gregalemanifest.AgentWebSearchConfig{AgentSearchProviderConfig: providers[0], MaxResults: search.MaxResults,
		AllowDomains: search.AllowDomains, DenyDomains: search.DenyDomains}
	if len(providers) > 1 {
		out.WebSearch.Fallback = &providers[1]
	}
	return nil
}

func pullConnections(out *gregalemanifest.AgentConfig, connections []api.AgentConnection, names agentNames) error {
	for _, c := range connections {
		connection := gregalemanifest.AgentConnectionConfig{Name: c.Name, Provider: c.Provider, Path: c.Path, Trusted: c.Trusted}
		if c.Integration != "" {
			name, ok := names.integrations[c.Integration]
			if !ok {
				return fmt.Errorf("the integration %s of its connection %s no longer exists", c.Integration, c.Name)
			}
			connection.Integration = name
		}
		for _, t := range c.Tools {
			connection.Tools = append(connection.Tools, gregalemanifest.AgentConnectionToolConfig{Name: t.Name, ReadOnly: t.ReadOnly, Mode: t.Mode})
		}
		out.Connections = append(out.Connections, connection)
	}
	return nil
}

func pullCallerTools(out *gregalemanifest.AgentConfig, tools []api.AgentCallerTool) error {
	for _, t := range tools {
		tool := gregalemanifest.AgentCallerToolConfig{Name: t.Name, Description: t.Description, ReadOnly: t.ReadOnly, Trusted: t.Trusted,
			Mode: t.Mode, Timeout: manifestSeconds(t.TimeoutSec)}
		if len(t.InputSchema) > 0 {
			if err := json.Unmarshal(t.InputSchema, &tool.InputSchema); err != nil {
				return fmt.Errorf("the input schema of its tool %s cannot be written to gregale.yaml: %w", t.Name, err)
			}
		}
		out.CallerTools = append(out.CallerTools, tool)
	}
	return nil
}

func manifestSeconds(seconds int) string {
	switch {
	case seconds == 0:
		return ""
	case seconds%60 == 0:
		return fmt.Sprintf("%dm", seconds/60)
	}
	return fmt.Sprintf("%ds", seconds)
}

// manifestUSD writes millicents as an exact amount; one USD is 100,000.
func manifestUSD(millicents int64) string {
	if millicents == 0 {
		return ""
	}
	fraction := strings.TrimRight(fmt.Sprintf("%05d", millicents%100_000), "0")
	for len(fraction) < 2 {
		fraction += "0"
	}
	return fmt.Sprintf("%d.%s", millicents/100_000, fraction)
}

// mergeManifestAgents adds the agents to the manifest's agents: list and
// keeps the rest of the file. An agent it already declares is replaced only
// with force.
func mergeManifestAgents(before []byte, agents []gregalemanifest.AgentConfig, force bool) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(before, &document); err != nil {
		return nil, fmt.Errorf("read gregale.yaml: %w", err)
	}
	if len(document.Content) == 0 {
		document = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("gregale.yaml must be a YAML mapping")
	}
	list := devSetupMappingValue(root, "agents")
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "agents"}, list)
	}
	if list.Kind != yaml.SequenceNode {
		return nil, errors.New("gregale.yaml agents must be a list")
	}
	for _, agent := range agents {
		var value yaml.Node
		if err := value.Encode(agent); err != nil {
			return nil, err
		}
		at := slices.IndexFunc(list.Content, func(n *yaml.Node) bool {
			name := devSetupMappingValue(n, "name")
			return name != nil && name.Value == agent.Name
		})
		switch {
		case at < 0:
			list.Content = append(list.Content, &value)
		case force:
			list.Content[at] = &value
		default:
			return nil, fmt.Errorf("gregale.yaml already declares agent %q; --force replaces it", agent.Name)
		}
	}
	return encodeCheckedManifest(&document, before)
}

// encodeCheckedManifest writes an edited manifest with the indentation it had,
// and refuses one that is not valid.
func encodeCheckedManifest(document *yaml.Node, before []byte) ([]byte, error) {
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(devSetupIndent(before))
	if err := errors.Join(encoder.Encode(document), encoder.Close()); err != nil {
		return nil, err
	}
	manifest, err := gregalemanifest.ParseBytes(output.Bytes())
	if err != nil {
		return nil, fmt.Errorf("check gregale.yaml: %w", err)
	}
	if err := manifest.ValidateForPlan(api.PlanScale); err != nil {
		return nil, fmt.Errorf("check gregale.yaml: %w", err)
	}
	return output.Bytes(), nil
}

// writeAgentPrompt writes the prompt file below dir, following no link that
// leaves it. A file with other content is replaced only with force.
func writeAgentPrompt(dir string, agent gregalemanifest.AgentConfig, force bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	file := filepath.FromSlash(agent.Prompt)
	if err := root.Mkdir(filepath.Dir(file), 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	current, err := root.ReadFile(file)
	switch {
	case err == nil && string(current) == agent.PromptText:
		return nil
	case err == nil && !force:
		return fmt.Errorf("%s exists with other content; --force replaces it", agent.Prompt)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	return root.WriteFile(file, []byte(agent.PromptText), 0o644)
}

// cmdAgentAdopt hands an agent made through the API to an app.
func cmdAgentAdopt(args []string) int {
	fs := newFlagSet("agents adopt", flag.ContinueOnError)
	app := fs.String("app", "", "app whose gregale.yaml will manage the agent")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || *app == "" {
		PrintUsage(os.Stderr, agentAdoptUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.AdoptAgent(context.Background(), fs.Arg(0), *app)
	if err != nil {
		return printErr("Could not adopt the agent", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "%s now belongs to %s. Runs keep version %d until the app's next release", terminalSafe(out.Agent), terminalSafe(out.App), out.Version)
	return 0
}
