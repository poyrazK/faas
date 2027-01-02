package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Machine is the VM agentd asks schedd for.
type Machine struct {
	RAMMB         int
	VCPU          int
	CPUMillicores int
}

// prepare turns a claimed run into its machine and its guest request. Gregale
// renders the prompt; the guest never renders templates (ADR-20261027090010 §3).
// The claim has its overrides applied (overridden).
func prepare(claim agentstore.Claim) (Machine, agentrunproto.Request, error) {
	plan := api.Plan(claim.Plan)
	if !plan.Valid() || plan == api.PlanFree {
		return Machine{}, agentrunproto.Request{}, fmt.Errorf("the %q plan has no agent runs", claim.Plan)
	}
	idx := plan.PlanIndex()
	preset, isPreset := agentpresets.Lookup(claim.Harness.Preset)
	ram := agentstore.RunRAMMB(claim.RAMMB, claim.Harness.Preset, plan)
	vcpu := api.AgentRunVCPUMax[idx]
	machine := Machine{RAMMB: ram, VCPU: vcpu, CPUMillicores: vcpu * 1000}

	prompt := agentharness.RenderPrompt(claim.Template, claim.Prompt, claim.Inputs) + customerFilesNote(claim)
	filesNote := conversationFilesNote(claim)
	// prompt.txt can hold both notes too.
	claim.EarlierTries = agentfanout.FitTries(claim.EarlierTries, api.AgentRunInputFilesMax/2,
		(api.AgentRunInputFilesMaxBytes-len(prompt)-len(claim.Inputs)-len(claim.ResultSchema)-len(filesNote)-len(agentfanout.FeedbackNote(claim.EarlierTries)))/2)
	triesNote := agentfanout.FeedbackNote(claim.EarlierTries)
	if claim.Override.ModelsOnly && claim.Prompt != nil {
		prompt = *claim.Prompt // the judge's prompt is complete; the template is the candidates'
	}
	command := claim.Harness.Run
	if len(command) == 0 && isPreset {
		command = preset.Run
	}
	presetCommand := isPreset && ownCommand(claim, preset)
	resumed := false
	if c := claim.Continue; c != nil && c.Session && presetCommand && len(preset.Continue) > 0 && claim.Prompt != nil {
		// The harness resumes its own conversation, which already holds the
		// template: it only needs the new prompt (ADR-20261223080000).
		command, prompt, resumed = preset.Continue, *claim.Prompt, true
	}
	if !presetCommand {
		prompt, filesNote = withFilesNote(prompt, filesNote), ""
	}
	if len(command) == 0 {
		return Machine{}, agentrunproto.Request{}, errors.New("the agent version has no command")
	}
	event := []byte(claim.Inputs)
	if len(event) == 0 {
		event = []byte(`{}`)
	}
	env := map[string]string{api.AgentRunIDEnv: claim.RunID}
	if isPreset {
		for name, value := range preset.Env {
			env[name] = value
		}
	}
	var basePaths map[string]string
	if isPreset {
		basePaths = presetModelBasePaths[preset.Name]
	}
	modelEnv(env, claim.Harness.Models, claim.Integrations, basePaths)
	capabilityEnv(env, claim)
	if claim.Override.TestCommand != "" {
		env[testCommandEnv] = claim.Override.TestCommand
	}
	if claim.Continue != nil {
		env[continuedFromEnv] = claim.Continue.FromRunID
		// A conversation holds the files of all its turns, not only of the
		// one that failed.
		if claim.Continue.FromUnsuccessful && claim.ConversationID == "" {
			env[agentrunproto.ReturnKeptOutputsEnv] = "1"
		}
	}
	command = wireCommand(claim, env, command, preset, presetCommand)
	var notes []string
	if filesNote != "" {
		notes = append(notes, filesNote)
	}
	if presetCommand && triesNote != "" {
		notes = append(notes, triesNote)
	}
	if presetCommand && mayHaveRepository(claim) && !resumed { // a resumed conversation already holds the note
		notes = append(notes, agentharness.RepositoryNote)
	}
	if presetCommand && claim.GitHub != nil && !resumed {
		notes = append(notes, agentharness.PullRequestNote)
	}
	var budget int64
	if len(claim.Integrations) > 0 {
		budget = aiBudget(claim)
	}
	agentharness.LimitsEnv(env, claim.TimeoutSec, budget)
	if presetCommand { // a resumed conversation has new limits
		notes = append(notes, agentharness.LimitsNote(claim.TimeoutSec, budget))
	}
	if len(claim.Memories) > 0 && !resumed {
		notes = append(notes, agentharness.MemoryNote(claim.Memories))
	}
	if presetCommand && len(claim.ResultSchema) > 0 {
		notes = append(notes, agentharness.ResultSchemaNote)
	}
	if presetCommand && env[agentrunproto.ReturnKeptOutputsEnv] != "" {
		notes = append(notes, agentharness.KeptOutputsNote)
	}
	if note := deliveryNotes(claim.Deliveries); presetCommand && note != "" {
		notes = append(notes, note)
	}
	private := privateAccess(claim)
	if presetCommand && private != nil { // a resumed conversation may have a newer version's
		notes = append(notes, agentharness.PrivateNote(private))
	}
	args := withPrompt(command, agentharness.PromptArgument(prompt, notes...))
	inCode := slices.Equal(claim.Harness.Run, agentcode.RunCommand())
	if !presetCommand && !inCode && triesNote != "" {
		// Such a command may hold the prompt inside a longer argument, or more
		// than once: without room for the note only prompt.txt has it.
		prompt += "\n\n" + triesNote
		if noted := withPrompt(command, agentharness.PromptArgument(prompt, notes...)); agentrunproto.ValidateArguments(noted) == nil {
			args = noted
		}
	}
	req := agentrunproto.Request{
		Version: agentrunproto.Version, RunID: claim.RunID, Command: args, Env: env,
		Files: []agentrunproto.File{
			{Path: "prompt.txt", Content: []byte(prompt)},
			{Path: "event.json", Content: event},
		},
		TimeoutSec: claim.TimeoutSec, MaxLogBytes: api.AgentRunLogMaxBytes, MaxResultBytes: api.AgentResultMaxBytes[idx],
		MaxOutputFiles: api.AgentRunOutputFilesMax, MaxOutputBytes: api.AgentRunOutputFilesMaxBytes, PrivateHosts: private.Hosts(),
	}
	if _, built := agentimage.Digest(claim.Harness.Image); built && isPreset && claim.Override.TestCommand == "" {
		req.PresetBase = preset.Name // a test command starts no harness
	}
	if note := codeNotes(claim, triesNote); inCode && note != "" {
		req.Files = append(req.Files, agentrunproto.File{Path: agentcode.NotesFile, Content: []byte(note)})
	}
	if len(claim.ResultSchema) > 0 {
		req.Files = append(req.Files, agentrunproto.File{Path: api.AgentResultSchemaFile, Content: claim.ResultSchema})
	}
	for _, f := range agentfanout.FeedbackFiles(claim.EarlierTries) {
		req.Files = append(req.Files, agentrunproto.File{Path: f.Path, Content: f.Content})
	}
	if err := req.Validate(); err != nil {
		return Machine{}, agentrunproto.Request{}, err
	}
	return machine, req, nil
}

// codeNotes is what an agent in code is told beside its prompt. The program
// around it adds them to the first message: in prompt.txt they would take the
// place of the run's inputs.
func codeNotes(claim agentstore.Claim, triesNote string) string {
	var notes []string
	if triesNote != "" {
		notes = append(notes, triesNote)
	}
	if len(claim.Memories) > 0 && claim.Continue == nil { // a continued conversation already holds them
		notes = append(notes, agentharness.MemoryNote(claim.Memories))
	}
	return strings.Join(notes, "\n\n")
}

// privateAccess is what the run may reach privately. A platform tenant's run
// has none: the account's internal apps are not for its customers.
func privateAccess(claim agentstore.Claim) *api.AgentPrivateAccess {
	if claim.TenantID != "" || claim.CapabilityPolicy == nil {
		return nil
	}
	return claim.CapabilityPolicy.Private
}

// withPrompt is the command with the prompt in its placeholders.
func withPrompt(command []string, prompt string) []string {
	args := make([]string, len(command))
	for i, arg := range command {
		args[i] = strings.ReplaceAll(arg, agentpresets.PromptPlaceholder, prompt)
	}
	return args
}

// ownCommand reports whether the version runs the preset's own command.
func ownCommand(claim agentstore.Claim, preset agentpresets.Preset) bool {
	return len(claim.Harness.Run) == 0 || slices.Equal(claim.Harness.Run, preset.Run)
}

// wireCommand gives a harness command its tools, permissions, models and
// starting directory. A seller's own command is left as written.
func wireCommand(claim agentstore.Claim, env map[string]string, command []string, preset agentpresets.Preset, presetCommand bool) []string {
	command = wireCapabilities(env, command, preset, presetCommand)
	command = agentharness.WirePermissions(env, command, preset, presetCommand)
	command = agentharness.WireModels(env, command, preset, presetCommand)
	if presetCommand && mayHaveRepository(claim) {
		command = agentharness.StartInRepository(command)
	}
	return command
}

// mayHaveRepository reports whether the run's VM can hold /input/repo. A
// continued run gets it back with the workspace, which only the guest reads.
func mayHaveRepository(claim agentstore.Claim) bool {
	return claim.Checkout != nil || claim.Source != nil || claim.Continue != nil
}

// modelProviders is how each provider's SDK reaches the gateway: the path
// under /i/{integration} its base URL ends at, and the key variable the SDK
// refuses to start without. The relay replaces the placeholder key with the
// integration's credential (ADR-989), so no model key enters the VM.
var modelProviders = map[string]struct{ basePath, keyVar string }{
	api.AgentModelOpenAI:    {basePath: "/v1", keyVar: "OPENAI_API_KEY"},
	api.AgentModelAnthropic: {basePath: "", keyVar: "ANTHROPIC_API_KEY"},
}

// relayPlaceholderKey satisfies SDKs that require a key to be set.
const relayPlaceholderKey = "gregale-relay"

// presetModelBasePaths overrides a provider's base path for a preset
// harness that reads the same variable with a different meaning. OpenCode's
// AI SDK takes ANTHROPIC_BASE_URL to include /v1 and posts to .../messages,
// where the Anthropic SDK (Claude Code) appends /v1/messages itself; the
// integration allows only /v1 paths (metal check 2026-11-20).
var presetModelBasePaths = map[string]map[string]string{
	"opencode": {api.AgentModelAnthropic: "/v1"},
}

// modelEnv points each provider's base-URL variable at its integration
// through the relay (ADR-20261027090010 §3). A provider with no integration gets
// nothing, so the harness fails fast instead of reaching a provider directly.
// basePaths, when set, replaces a provider's base path for the harness.
func modelEnv(env, models, integrations, basePaths map[string]string) {
	for provider, id := range integrations {
		variable, shape := models[provider], modelProviders[provider]
		if variable == "" || id == "" {
			continue
		}
		if path, ok := basePaths[provider]; ok {
			shape.basePath = path
		}
		env[variable] = agentrunproto.OutboundRelayEndpoint + "/i/" + id + shape.basePath
		if shape.keyVar != "" && env[shape.keyVar] == "" {
			env[shape.keyVar] = relayPlaceholderKey
		}
	}
}

// capabilityEnv points the harness at the capability gateway's MCP endpoint
// when the version's policy allows a tool (ADR-20261027090016 amendment 1).
// The gateway lists only the tools that are allowed and switched on. A
// version with memory searches it there, and a conversation's turn asks its
// user there, whatever the policy.
func capabilityEnv(env map[string]string, claim agentstore.Claim) {
	if claim.Memory || claim.ConversationID != "" || len(claim.CapabilityPolicy.ListedTools()) > 0 {
		env[api.AgentCapabilityMCPURLEnv] = agentrunproto.OutboundRelayEndpoint + api.AgentCapabilityMCPPath
	}
}

// aiBudget is the run's model spend cap: the version's, or the plan's
// default (ADR-20261027090010 Limits). A run for a mission task gets at most
// what its mission has left (ADR-20261225073835 §5), and a turn what its
// conversation has left (ADR-20261224213000 amendment 6).
func aiBudget(claim agentstore.Claim) int64 {
	budget := ownAIBudget(claim)
	for _, left := range []int64{claim.MissionBudgetMillicents, claim.ConversationBudgetMillicents} {
		if left > 0 && left < budget {
			budget = left
		}
	}
	return budget
}

func ownAIBudget(claim agentstore.Claim) int64 {
	if claim.AIBudgetMillicents > 0 {
		return claim.AIBudgetMillicents
	}
	plan := api.Plan(claim.Plan)
	if !plan.Valid() {
		return 0
	}
	return api.AgentRunAIBudgetDefaultMillicents[plan.PlanIndex()]
}

// customerFilesNote tells the harness which files the customer sent and where
// they are (ADR-20261222164500 amendment 9). The names are the customer's, so
// they are quoted as JSON. A continued run gets the note too: only a resumed
// session still holds it, and that takes the new prompt alone.
func customerFilesNote(claim agentstore.Claim) string {
	if claim.Source == nil || len(claim.CustomerFiles) == 0 {
		return ""
	}
	names := make([]string, 0, len(claim.CustomerFiles))
	for _, f := range claim.CustomerFiles {
		names = append(names, f.Name)
	}
	list, err := json.Marshal(names)
	if err != nil { // strings always encode
		return ""
	}
	return "\n\nFiles sent with this request, in /input/" + agentrunproto.CheckoutDir + "/" + agentrunproto.CustomerFilesDir + ": " + string(list)
}
