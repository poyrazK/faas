package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var (
	agentName = regexp.MustCompile(fmt.Sprintf(`^[a-z][a-z0-9-]{0,%d}$`, api.AgentNameMaxLen-1))
	envName   = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	dedupeKey = regexp.MustCompile(fmt.Sprintf(`^[\x21-\x7e]{1,%d}$`, api.AgentRunDedupeKeyMaxLen))
	// repository and commit match agent_runs' CHECKs: owner/name, and a
	// full commit SHA so a run always sees the same tree.
	repository = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}/[A-Za-z0-9._-]{1,100}$`)
	commitSHA  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// resultField names a top-level result.json string a delivery carries.
	resultField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	// objectPrefix is a bucket delivery's key prefix: S3's safe characters,
	// ending in a slash.
	objectPrefix = regexp.MustCompile(`^[A-Za-z0-9!_.*'()-][A-Za-z0-9!_.*'()/-]{0,199}/$`)
)

var modelProviders = map[string]bool{api.AgentModelOpenAI: true, api.AgentModelAnthropic: true}

var runStates = map[string]bool{
	agentstore.StateQueued: true, agentstore.StateStarting: true, agentstore.StateRunning: true,
	agentstore.StateVerifying: true, agentstore.StateDelivering: true, agentstore.StateSucceeded: true, agentstore.StateFailed: true,
	agentstore.StateTimedOut: true, agentstore.StateOutOfMemory: true, agentstore.StateCancelled: true,
}

func validName(name string) *api.Problem {
	if !agentName.MatchString(name) {
		return api.ErrValidation(fmt.Sprintf("name must be 1-%d characters of a-z, 0-9 and '-', starting with a letter", api.AgentNameMaxLen))
	}
	return nil
}

func validDescription(d string) *api.Problem {
	if utf8.RuneCountInString(d) > api.AgentDescriptionMaxLen || !utf8.ValidString(d) || strings.ContainsRune(d, 0) {
		return api.ErrValidation(fmt.Sprintf("description must be valid text of at most %d characters", api.AgentDescriptionMaxLen))
	}
	return nil
}

// versionSpec validates a version against the account's plan. first is the
// agent's first version: only it takes the presets' default policy, so a
// later version never gains tools its seller did not name.
// apiVersionSpec validates a version made through the API, which has no
// source to build an image from (ADR-20261223120000 §6).
func (h *Handler) apiVersionSpec(in api.AgentVersionSpec, plan api.Plan, first bool) (agentstore.VersionSpec, *api.Problem) {
	if in.Harness.Image != "" {
		return agentstore.VersionSpec{}, api.ErrValidation("harness.image cannot be set through the API; use harness.preset, or declare harness.build in gregale.yaml")
	}
	if len(in.OutcomeChecks) > 0 {
		return agentstore.VersionSpec{}, api.ErrValidation("outcome_checks cannot be set through the API; declare them in gregale.yaml, and run `gregale agent adopt` to let an app manage an agent made through the API")
	}
	return h.versionSpec(in, plan, first)
}

func (h *Handler) versionSpec(in api.AgentVersionSpec, plan api.Plan, first bool) (agentstore.VersionSpec, *api.Problem) {
	harness, prob := validHarness(in.Harness)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	if prob := validText("prompt_template", in.PromptTemplate, api.AgentPromptTemplateMaxBytes); prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	if in.PromptTemplate == "" {
		return agentstore.VersionSpec{}, api.ErrValidation("prompt_template is required")
	}
	idx := plan.PlanIndex()
	ramMax, timeoutMax := api.AgentRunRAMMBMax[idx], api.AgentRunTimeoutShortMaxSec[idx]
	if h.LongRuns {
		timeoutMax = api.AgentRunTimeoutMaxSec[idx]
	}
	switch {
	case in.RAMMB < 0 || (in.RAMMB > 0 && (in.RAMMB < api.AgentRunRAMMBMin || in.RAMMB%api.AgentRunRAMMBMin != 0)):
		return agentstore.VersionSpec{}, api.ErrValidation(fmt.Sprintf("ram_mb must be a multiple of %d MB, or omitted to size runs automatically", api.AgentRunRAMMBMin))
	case in.RAMMB > ramMax:
		return agentstore.VersionSpec{}, api.ErrAgentLimit(plan, "AgentRunRAMMBMax", ramMax, in.RAMMB)
	case in.TimeoutSec < 0:
		return agentstore.VersionSpec{}, api.ErrValidation("timeout_sec must be positive, or omitted for the default")
	}
	timeout := in.TimeoutSec
	if timeout == 0 {
		timeout = min(api.AgentRunTimeoutDefaultSec, timeoutMax)
	}
	if timeout == 0 || timeout > timeoutMax {
		return agentstore.VersionSpec{}, api.ErrAgentLimit(plan, "AgentRunTimeoutMaxSec", timeoutMax, max(timeout, 1))
	}
	if prob := validCheckpoints(in, harness); prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	if in.LoopLimit != 0 && (in.LoopLimit < api.AgentRunLoopRepeatsMin || in.LoopLimit > api.AgentRunLoopLimitMax) {
		return agentstore.VersionSpec{}, api.ErrValidation(fmt.Sprintf(
			"loop_limit must be between %d and %d, or omitted to never stop a looping run", api.AgentRunLoopRepeatsMin, api.AgentRunLoopLimitMax))
	}
	fanout, prob := validFanout(in.Fanout, plan, harness.Preset, in.Integrations)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	integrations, prob := validIntegrations(in.Integrations, harness)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	if in.AIBudgetMillicents < 0 || in.AIBudgetMillicents > api.MaxOutboundAICostMillicents {
		return agentstore.VersionSpec{}, api.ErrValidation(fmt.Sprintf(
			"ai_budget_millicents must be between 1 and %d, or omitted for the plan's default", api.MaxOutboundAICostMillicents))
	}
	deliveries, prob := validDeliveries(in.Deliveries)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	schema, prob := validResultSchema(in.ResultSchema)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	if p := in.CapabilityPolicy; p != nil && !h.ToolRulesEnabled && len(p.Rules)+len(p.Limits) > 0 {
		return agentstore.VersionSpec{}, api.ErrValidation("tool rules and limits are not available yet; leave them out of the version")
	}
	policy, prob := validCapabilityPolicy(in.CapabilityPolicy, plan, h.WebSearchEnabled, h.ConnectionsEnabled, h.CallerToolsEnabled, h.PrivateEnabled)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	memory, prob := validMemory(in.Memory, in.RecordContent, integrations)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	scoring, prob := validScoring(in.Scoring, integrations)
	if prob != nil {
		return agentstore.VersionSpec{}, prob
	}
	if first && in.CapabilityPolicy == nil && harness.Preset != "" {
		policy = PresetDefaultPolicy(h.PresetDefaultTools)
	}
	return agentstore.VersionSpec{Harness: harness, PromptTemplate: in.PromptTemplate, RAMMB: in.RAMMB, TimeoutSec: timeout,
		Integrations: integrations, AIBudgetMillicents: in.AIBudgetMillicents, Deliveries: deliveries,
		NoModelWaitPause: in.PauseDuringModelCalls != nil && !*in.PauseDuringModelCalls, CapabilityPolicy: policy,
		RecordContent: in.RecordContent, KeepWorkspace: in.KeepWorkspace, LoopLimit: in.LoopLimit, Checkpoints: in.Checkpoints, Memory: memory, Scoring: scoring, ResultSchema: schema, Fanout: fanout}, nil
}

// validCheckpoints refuses checkpoints for a version whose runs would take
// none: only a preset's own command has a session to go back to.
func validCheckpoints(in api.AgentVersionSpec, harness agentstore.Harness) *api.Problem {
	if !in.Checkpoints {
		return nil
	}
	if !in.KeepWorkspace {
		return api.ErrValidation("checkpoints needs keep_workspace")
	}
	preset, ok := agentpresets.Lookup(harness.Preset)
	if !ok || !slices.Equal(harness.Run, preset.Run) || len(preset.Continue) == 0 {
		return api.ErrValidation("checkpoints needs a preset harness with its own command; omit harness.run")
	}
	return nil
}

// validDeliveries allows each known destination once. Every destination but a
// bucket carries a named result.json field; an email goes only to the account's
// own address; a bucket delivery names one of the
// account's buckets and a key prefix, and the store checks the bucket.
func validDeliveries(in []api.AgentDelivery) ([]agentstore.Delivery, *api.Problem) {
	if len(in) > api.AgentDeliveriesPerVersionMax {
		return nil, api.ErrValidation(fmt.Sprintf("a version declares at most %d deliveries", api.AgentDeliveriesPerVersionMax))
	}
	var out []agentstore.Delivery
	seen := map[string]bool{}
	for i, d := range in {
		if prob := validDelivery(i, d, seen[d.Type]); prob != nil {
			return nil, prob
		}
		seen[d.Type] = true
		delivery := agentstore.Delivery{Type: d.Type, Field: d.Field}
		if d.Type == api.AgentDeliveryBucket {
			delivery.Field, delivery.Bucket, delivery.Prefix = "", strings.ToLower(d.Bucket), d.Prefix
			if delivery.Prefix == "" {
				delivery.Prefix = api.AgentDeliveryDefaultPrefix
			}
		}
		out = append(out, delivery)
	}
	return out, nil
}

func validDelivery(i int, d api.AgentDelivery, seen bool) *api.Problem {
	_, bucketErr := uuid.Parse(d.Bucket)
	bucket := d.Type == api.AgentDeliveryBucket
	switch {
	case !api.ValidAgentDeliveryType(d.Type):
		return api.ErrValidation(fmt.Sprintf("deliveries[%d].type must be one of %s", i, strings.Join(api.AgentDeliveryTypes, ", ")))
	case seen:
		return api.ErrValidation(fmt.Sprintf("deliveries[%d]: a version declares each delivery type once", i))
	case d.Field != "" && (bucket || !resultField.MatchString(d.Field)):
		return api.ErrValidation(fmt.Sprintf("deliveries[%d].field must name a top-level result.json field; a bucket delivery has none", i))
	case bucket && bucketErr != nil:
		return api.ErrValidation(fmt.Sprintf("deliveries[%d].bucket must be a bucket ID", i))
	case bucket && d.Prefix != "" && (!objectPrefix.MatchString(d.Prefix) || strings.Contains(d.Prefix, "//") ||
		strings.Contains("/"+d.Prefix, "/../") || strings.Contains("/"+d.Prefix, "/./")):
		return api.ErrValidation(fmt.Sprintf("deliveries[%d].prefix must be a clean key prefix ending in a slash", i))
	case !bucket && (d.Bucket != "" || d.Prefix != ""):
		return api.ErrValidation(fmt.Sprintf("deliveries[%d]: only a bucket delivery names a bucket or prefix", i))
	}
	return nil
}

// validResultSchema requires a JSON Schema the platform can check offline.
func validResultSchema(raw json.RawMessage) (json.RawMessage, *api.Problem) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if len(raw) > api.AgentResultSchemaMaxBytes || !agentrunproto.IsJSONObject(raw) || bytes.Contains(raw, []byte(`\u0000`)) {
		return nil, api.ErrValidation(fmt.Sprintf("result_schema must be a JSON Schema object of at most %d bytes", api.AgentResultSchemaMaxBytes))
	}
	if _, err := executionworkflow.CompileResultSchema(raw); err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	return raw, nil
}

// validIntegrations requires each provider to be one the harness reads a
// base URL for, and each value to be an integration ID. The store checks
// the integration itself in the version's transaction. An agent of a preset
// may also name a provider that only another preset reads, because a run may
// fan out to that preset (ADR-20261224162000), but not only such ones: its
// own harness would have no model.
func validIntegrations(in map[string]string, harness agentstore.Harness) (map[string]string, *api.Problem) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > api.AgentModelIntegrationsMax {
		return nil, api.ErrValidation(fmt.Sprintf("integrations has %d entries; at most %d are allowed", len(in), api.AgentModelIntegrationsMax))
	}
	out := make(map[string]string, len(in))
	for provider, raw := range in {
		if _, ok := harness.Models[provider]; !ok && (harness.Preset == "" || !agentpresets.Reads(provider)) {
			return nil, api.ErrValidation(fmt.Sprintf("integrations.%s: the harness reads no base URL for %q (harness.models)", provider, provider))
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, api.ErrValidation(fmt.Sprintf("integrations.%s must be an AI gateway integration ID", provider))
		}
		out[provider] = id.String()
	}
	if !agentpresets.ReadsOne(harness.Models, in) {
		return nil, api.ErrValidation(fmt.Sprintf("integrations: the harness reads none of these providers; add one for %s", strings.Join(slices.Sorted(maps.Keys(harness.Models)), " or ")))
	}
	return out, nil
}

func validHarness(in api.AgentHarness) (agentstore.Harness, *api.Problem) {
	_, built := agentimage.Digest(in.Image)
	switch {
	case in.Image != "" && !built:
		return agentstore.Harness{}, api.ErrValidation("harness.image must be an image Gregale built")
	case built && in.Preset == "" && len(in.Run) == 0:
		return agentstore.Harness{}, api.ErrValidation("harness.run is required with harness.build unless harness.preset is set")
	case in.Preset == "" && !built:
		return agentstore.Harness{}, api.ErrValidation("harness.preset is required")
	case in.Preset != "" && !isPreset(in.Preset):
		return agentstore.Harness{}, api.ErrValidation(fmt.Sprintf("harness.preset %q is not one of %s", in.Preset, strings.Join(agentpresets.Names(), ", ")))
	case len(in.Run) > api.AgentHarnessArgsMax:
		return agentstore.Harness{}, api.ErrValidation(fmt.Sprintf("harness.run has %d entries; at most %d are allowed", len(in.Run), api.AgentHarnessArgsMax))
	}
	for i, arg := range in.Run {
		if arg == "" {
			return agentstore.Harness{}, api.ErrValidation(fmt.Sprintf("harness.run[%d] is empty", i))
		}
		if prob := validText(fmt.Sprintf("harness.run[%d]", i), arg, api.AgentHarnessArgMaxBytes); prob != nil {
			return agentstore.Harness{}, prob
		}
	}
	for provider, variable := range in.Models {
		if !modelProviders[provider] {
			return agentstore.Harness{}, api.ErrValidation(fmt.Sprintf("harness.models: %q is not one of openai, anthropic", provider))
		}
		if !envName.MatchString(variable) || strings.HasPrefix(variable, "FAAS_") || strings.HasPrefix(variable, "GREGALE_") {
			return agentstore.Harness{}, api.ErrValidation(fmt.Sprintf("harness.models.%s must name an environment variable outside FAAS_ and GREGALE_", provider))
		}
	}
	return withPresetDefaults(agentstore.Harness{Preset: in.Preset, Image: in.Image, Run: in.Run, Models: in.Models}), nil
}

func isPreset(name string) bool {
	_, ok := agentpresets.Lookup(name)
	return ok
}

// withPresetDefaults records a preset's command and model variables on the
// version when the caller gave none, so a version shows exactly what runs
// and stays fixed when the catalog's defaults change later.
func withPresetDefaults(h agentstore.Harness) agentstore.Harness {
	preset, ok := agentpresets.Lookup(h.Preset)
	if !ok {
		return h
	}
	if len(h.Run) == 0 {
		h.Run = preset.Run
	}
	if len(h.Models) == 0 {
		h.Models = preset.Models
	}
	return h
}

// runContextRef is an agent context name with an optional version
// (ADR-20261027090019 §3).
var runContextRef = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(?:@([1-9][0-9]{0,8}))?$`)

// runRequest validates a run admission's caller-supplied fields.
func runRequest(in api.CreateAgentRunRequest) (agentstore.Admission, *api.Problem) {
	a := agentstore.Admission{Version: in.Version, DedupeKey: in.DedupeKey, Prompt: in.Prompt, Trigger: "api",
		InputUntrusted: in.InputUntrusted}
	if in.FromStep != nil && (in.ContinueFrom == "" || *in.FromStep < 0) {
		return a, api.ErrValidation("from_step is a step of the run in continue_from, from 0")
	}
	if in.ContinueFrom != "" {
		if prob := validContinuation(in); prob != nil {
			return a, prob
		}
		a.ContinueFrom, a.FromStep = strings.ToLower(in.ContinueFrom), in.FromStep
	}
	if in.Version < 0 {
		return a, api.ErrValidation("version must be positive, or omitted for the latest")
	}
	if in.Tenant != "" {
		id, err := uuid.Parse(in.Tenant)
		if err != nil {
			return a, api.ErrValidation("tenant must be a platform tenant ID")
		}
		a.TenantID = id.String()
	}
	if in.AIBudgetMillicents < 0 || in.AIBudgetMillicents > api.MaxOutboundAICostMillicents {
		return a, api.ErrValidation(fmt.Sprintf("ai_budget_millicents must be between 1 and %d, or omitted for the agent's budget",
			api.MaxOutboundAICostMillicents))
	}
	a.AIBudgetMillicents = in.AIBudgetMillicents
	if in.DedupeKey != "" && !dedupeKey.MatchString(in.DedupeKey) {
		return a, api.ErrValidation(fmt.Sprintf("dedupe_key must be 1-%d printable ASCII characters without spaces", api.AgentRunDedupeKeyMaxLen))
	}
	if in.Prompt != nil {
		if prob := validText("prompt", *in.Prompt, api.AgentRunPromptMaxBytes); prob != nil {
			return a, prob
		}
	}
	if in.Checkout != nil {
		checkout, prob := validCheckout(*in.Checkout)
		if prob != nil {
			return a, prob
		}
		a.Checkout = &checkout
	}
	if in.Context != "" {
		if in.Checkout != nil {
			return a, api.ErrValidation("a run takes a context or a checkout, not both")
		}
		m := runContextRef.FindStringSubmatch(in.Context)
		if m == nil {
			return a, api.ErrValidation("context must be an agent context name, or name@version")
		}
		a.Context = &agentstore.RunContext{Name: m[1]}
		if m[3] != "" {
			a.Context.Version, _ = strconv.Atoi(m[3])
		}
	}
	if in.GitHub != nil {
		target, prob := validGitHubTarget(*in.GitHub)
		if prob != nil {
			return a, prob
		}
		a.GitHub = &target
	}
	inputs := bytes.TrimSpace(in.Inputs)
	if len(inputs) == 0 || bytes.Equal(inputs, []byte("null")) {
		return a, nil
	}
	var object map[string]json.RawMessage
	if len(inputs) > api.AgentRunInputsMaxBytes || json.Unmarshal(inputs, &object) != nil || object == nil {
		return a, api.ErrValidation(fmt.Sprintf("inputs must be a JSON object of at most %d bytes", api.AgentRunInputsMaxBytes))
	}
	// Postgres jsonb cannot hold a NUL character.
	if bytes.Contains(inputs, []byte(`\u0000`)) {
		return a, api.ErrValidation("inputs must not contain NUL characters")
	}
	a.Inputs = json.RawMessage(inputs)
	return a, nil
}

// validContinuation refuses what a follow-up run takes from the run it
// continues, so a request never seems to change it.
func validContinuation(in api.CreateAgentRunRequest) *api.Problem {
	if _, err := uuid.Parse(in.ContinueFrom); err != nil {
		return api.ErrValidation("continue_from must be an agent run ID")
	}
	if in.Version != 0 || in.Tenant != "" || in.Checkout != nil || in.Context != "" || in.GitHub != nil {
		return api.ErrValidation("a run with continue_from takes its version, tenant, checkout and github target from that run; omit them, and context")
	}
	if in.Fanout != nil {
		return api.ErrValidation("a run with continue_from goes on from one run's files; omit fanout")
	}
	if in.Prompt == nil || strings.TrimSpace(*in.Prompt) == "" {
		return api.ErrValidation("a run with continue_from needs a prompt: what the agent should do next")
	}
	return nil
}

func validCheckout(in api.AgentCheckout) (agentstore.Checkout, *api.Problem) {
	commit := strings.ToLower(in.Commit)
	owner, name, _ := strings.Cut(in.Repository, "/")
	switch {
	case in.Branch != "" && !api.ValidAgentCheckoutBranch(in.Branch):
		return agentstore.Checkout{}, api.ErrValidation("checkout.branch must be the name of a branch, such as main")
	case !repository.MatchString(in.Repository) || owner == "." || owner == ".." || name == "." || name == "..":
		return agentstore.Checkout{}, api.ErrValidation("checkout.repository must be a GitHub repository as owner/name")
	case (in.Branch == "" || in.Commit != "") && !commitSHA.MatchString(commit):
		return agentstore.Checkout{}, api.ErrValidation("checkout.commit must be a full 40-character commit SHA; or give checkout.branch")
	case in.InstallationID < 0:
		return agentstore.Checkout{}, api.ErrValidation("checkout.installation_id must be a GitHub installation ID, or omitted")
	}
	return agentstore.Checkout{Repository: in.Repository, Commit: commit, Branch: in.Branch, InstallationID: in.InstallationID}, nil
}

func validGitHubTarget(in api.AgentGitHubTarget) (agentstore.GitHubTarget, *api.Problem) {
	owner, name, _ := strings.Cut(in.Repository, "/")
	switch {
	case !repository.MatchString(in.Repository) || owner == "." || owner == ".." || name == "." || name == "..":
		return agentstore.GitHubTarget{}, api.ErrValidation("github.repository must be a GitHub repository as owner/name")
	case in.Number <= 0:
		return agentstore.GitHubTarget{}, api.ErrValidation("github.number must be an issue or pull request number")
	case in.InstallationID < 0:
		return agentstore.GitHubTarget{}, api.ErrValidation("github.installation_id must be a GitHub installation ID, or omitted")
	}
	return agentstore.GitHubTarget{Repository: in.Repository, Number: in.Number, InstallationID: in.InstallationID}, nil
}

func validText(field, s string, maxBytes int) *api.Problem {
	if len(s) > maxBytes {
		return api.ErrValidation(fmt.Sprintf("%s is %d bytes; at most %d are allowed", field, len(s), maxBytes))
	}
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return api.ErrValidation(field + " must be UTF-8 text without NUL characters")
	}
	return nil
}
