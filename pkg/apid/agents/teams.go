package agents

// ADR-20261229103500: agent teams of an app's gregale.yaml. The server gates
// these routes on the agent_teams flag and the mission flags before calling
// them.
import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type teamStore interface {
	ResolveTeams(ctx context.Context, in agentstore.TeamDeploy, teams map[string]api.AgentTeamDefinition, now time.Time) (map[string]int, error)
	ReleasedTeams(ctx context.Context, appID string) ([]api.AgentTeam, error)
	StartTeam(ctx context.Context, in agentstore.TeamStart, now time.Time) (agentstore.MissionView, *api.AgentMissionTeam, bool, error)
	MissionTeam(ctx context.Context, id string) (*api.AgentMissionTeam, error)
	QueueMissionTeamNotices(ctx context.Context, pageBase string, now time.Time) error
	MissionTeams(ctx context.Context, missions []string) (map[string]*api.AgentMissionTeam, error)
	TeamRoles(ctx context.Context, in agentstore.TeamRole, now time.Time) ([]api.AgentTeamRole, error)
	FillTeamRole(ctx context.Context, in agentstore.TeamRole, now time.Time) (api.AgentTeamRole, error)
	OpenTeamRole(ctx context.Context, in agentstore.TeamRole) error
}

var _ teamStore = (*agentstore.Store)(nil)

// ResolveTeams returns the team versions a deployment of m pins. The agents
// m declares must have been resolved first. buckets is the app and scope whose
// buckets the teams name.
func (h *Handler) ResolveTeams(ctx context.Context, acct state.Account, appID string, buckets agentstore.DeployTarget, m *gregalemanifest.Manifest) (json.RawMessage, *api.Problem) {
	if m == nil || len(m.Teams) == 0 {
		return noAgents, nil
	}
	var store teamStore
	if h != nil {
		store, _ = h.Store.(teamStore)
	}
	if store == nil {
		return nil, api.ErrCapacity("the agent store is unavailable on this control-plane host")
	}
	teams, err := m.AgentTeams()
	if err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	for name, def := range teams {
		if def.Deliver, err = teamDeliveries(def.Deliver); err != nil {
			return nil, api.ErrValidation(fmt.Sprintf("teams.%s: %v", name, err))
		}
		teams[name] = def
	}
	shared := map[string][]string{}
	for _, t := range m.Teams {
		for _, member := range t.Members {
			if member.Shared {
				shared[t.Name] = append(shared[t.Name], member.Agent)
			}
		}
	}
	pins, err := store.ResolveTeams(ctx, agentstore.TeamDeploy{AccountID: acct.ID, AppID: appID, Shared: shared, Buckets: buckets}, teams, h.now())
	if err != nil {
		return nil, h.teamProblem(acct, "agent_team.deploy", err)
	}
	raw, err := json.Marshal(pins)
	if err != nil {
		return nil, h.problem(acct, "agent_team.deploy", err)
	}
	return raw, nil
}

// teamDeliveries applies the API's checks of an agent's deliveries, which want
// a bucket's ID, and its defaults. It keeps the bucket names.
func teamDeliveries(declared []api.AgentTeamDelivery) ([]api.AgentTeamDelivery, error) {
	in := make([]api.AgentDelivery, len(declared))
	for i, d := range declared {
		in[i] = api.AgentDelivery{Type: d.Type, Field: d.Field, Prefix: d.Prefix}
		if d.Type == api.AgentDeliveryBucket {
			in[i].Bucket = uuid.Nil.String()
		}
	}
	valid, prob := validDeliveries(in)
	if prob != nil {
		return nil, errors.New(prob.Detail)
	}
	var out []api.AgentTeamDelivery
	for i, d := range valid {
		out = append(out, api.AgentTeamDelivery{Type: d.Type, Field: d.Field, Bucket: declared[i].Bucket, Prefix: d.Prefix})
	}
	return out, nil
}

func (h *Handler) teamProblem(acct state.Account, operation string, err error) *api.Problem {
	var member *agentstore.TeamMemberError
	var role *agentstore.TeamRoleError
	switch {
	case errors.As(err, &member) && member.Missing:
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Agent not found", member.Error())
	case errors.As(err, &member):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTeamNotReleased, "Team cannot start", member.Error())
	case errors.As(err, &role):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTeamRoleOpen, "Team cannot start", role.Error())
	case errors.Is(err, agentstore.ErrTeamRoleOpen):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Invitation not found", err.Error())
	case errors.Is(err, agentstore.ErrTeamKeyReused):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Idempotency key reused", err.Error())
	case errors.As(err, new(*agentstore.ReferenceError)), errors.As(err, new(*agentstore.EndpointBoundError)):
		return deployProblem(err)
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Team not found", "the app's live release has no team of this name")
	}
	return h.missionProblem(acct, operation, err)
}

func (h *Handler) teams(w http.ResponseWriter) (teamStore, bool) {
	store, ok := h.Store.(teamStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent teams are unavailable on this control-plane host"))
	}
	return store, ok
}

// ListTeams handles GET /v1/apps/{slug}/agent-teams.
func (h *Handler) ListTeams(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	store, ok := h.teams(w)
	if !ok {
		return
	}
	items, err := store.ReleasedTeams(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_team.list", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentTeamList{Items: items})
}

// StartTeam handles POST /v1/apps/{slug}/agent-teams/{name}/missions. The
// mission belongs to the app's account; caller is who starts it.
func (h *Handler) StartTeam(w http.ResponseWriter, r *http.Request, acct, caller state.Account, app state.App) {
	store, ok := h.teams(w)
	if !ok {
		return
	}
	var req api.StartAgentTeamRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AgentRequestMaxBytes) {
		return
	}
	a, prob := missionActor(r, caller, "")
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	in, err := h.teamStart(r, acct, app, req)
	if err != nil {
		api.WriteProblem(w, h.teamProblem(acct, "agent_team.start", err))
		return
	}
	in.Actor = a
	v, team, existing, err := store.StartTeam(r.Context(), in, h.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		api.WriteProblem(w, h.teamProblem(acct, "agent_team.start", err))
		return
	}
	if !existing {
		h.missionAudit(r, "agent_team.started", acct, map[string]any{"mission_id": v.ID, "app_id": app.ID, "team": team.Name, "version": team.Version, "budget_cents": v.BudgetCents})
	}
	out := missionAPI(v)
	out.Team = team
	if h.MissionPageBase != "" {
		out.PageURL = h.MissionPageBase + v.ID
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) teamStart(r *http.Request, acct state.Account, app state.App, req api.StartAgentTeamRequest) (agentstore.TeamStart, error) {
	in := agentstore.TeamStart{AccountID: acct.ID, OrgID: app.OrgID, AppID: app.ID, App: app.Slug, Name: r.PathValue("name"),
		BudgetCents: req.BudgetCents, Inputs: req.Inputs, IdempotencyKey: r.Header.Get("Idempotency-Key"),
		Limits: agentstore.MissionLimits{MaxDepth: api.AgentMissionDefaultDepth, MaxThreads: api.AgentMissionDefaultThreads,
			MaxHandoffs: api.AgentMissionDefaultHandoffs, MaxJobs: api.AgentMissionDefaultJobs}}
	if len(in.IdempotencyKey) > api.AgentTeamKeyMaxLen {
		return in, missionInput("Idempotency-Key must be at most %d characters", api.AgentTeamKeyMaxLen)
	}
	if req.Title != "" {
		title, err := missionTitle(req.Title)
		if err != nil {
			return in, err
		}
		in.Title = title
	}
	if h.missionWorkerStore() == nil {
		return in, missionInput("hosted agents cannot take tasks for this account yet")
	}
	_, allowed, err := h.MissionWorkerAccount(r.Context(), acct.ID)
	if err == nil && !allowed {
		err = missionInput("hosted agents cannot take tasks for this account yet")
	}
	return in, err
}

// queueTeamNotices tells meterd which teams wait for a person.
func (h *Handler) queueTeamNotices(ctx context.Context) error {
	store, ok := h.Store.(teamStore)
	if !ok || h.MissionsReleased == nil || h.MissionPageBase == "" {
		return nil
	}
	return store.QueueMissionTeamNotices(ctx, h.MissionPageBase, h.now())
}

type taskPromptTeam struct {
	Name   string          `json:"name"`
	Inputs json.RawMessage `json:"inputs,omitempty"`
	// InputsFile is where the run finds them when they are too large for
	// the prompt.
	InputsFile string `json:"inputs_file,omitempty"`
}

// teamInputsFile is the content of the file that holds the team's inputs; nil
// when they fit in the prompt.
func teamInputsFile(t *api.AgentMissionTeam) []byte {
	if t == nil || len(t.Inputs) <= api.AgentTeamInputsMaxBytes {
		return nil
	}
	var compact bytes.Buffer
	if json.Compact(&compact, t.Inputs) != nil || compact.Len() <= api.AgentTeamInputsMaxBytes {
		return nil
	}
	return compact.Bytes()
}

type taskPromptPlan struct {
	MaxTasks int `json:"max_tasks"`
	// Agents says what each agent that can get a task does.
	Agents map[string]string `json:"agents"`
}

const (
	teamInputsInstructions = `team.inputs is what the person or program that started this mission asked for.`

	teamInputsFileInstructions = `team.inputs_file is a JSON file with what started this mission. It is too large to show here: read what you need of it.`

	teamCheckoutInstructions = `The mission is about pull request #%d of %s. /input/repo holds the repository at its commit %s. Changes you make there stay in this run: to hand them over, write a patch to /work/output.`

	teamResultCheckoutInstructions = `The mission is about pull request #%d of %s. /input/repo holds the repository at its commit %s. Change the files there: once the team is done, your changes are opened as a pull request. Do not commit or push.`

	teamChangesInstructions = `A file ` + api.AgentRepositoryChangesFile + ` lists what an earlier run of the result task changed in the repository: each file's path, its new content in base64, or that it was deleted. /input/repo does not have those changes unless you made them in this workspace.`

	teamDeliverInstructions = `When the team is done, the text in these fields of your result.json is sent on: %s. Each must be a string that is not empty.`

	teamPlanInstructions = `This task plans the work for others. In result.json, write {"tasks": [{"key": "short-name", "title": "one line", "brief": "what to do, in Markdown", "agent": "who does it", "needs": ["key of another task in this list"]}]}, with at most plan.max_tasks tasks. agent must be one of plan.agents, which says what each one does. key is 1-64 lowercase letters, digits, dots, underscores or hyphens. needs is optional and lists tasks that must be done first. Each agent sees only its own task, the results of the tasks it needs, and the files on them, so a brief must say all it has to know.`

	teamCheckInstructions = `This task checks the work of task %d, whose result and files you have. Your result approves the work only if the value at %s %s. If it does not approve, the task goes back with your whole result, so say in it what must change.`
)

// addTeam adds what a team set on the task and returns the instructions for
// it.
func (p *taskPrompt) addTeam(t agentstore.MissionTaskRun) string {
	var parts []string
	if t.Team != nil {
		p.Team = &taskPromptTeam{Name: t.Team.Name, Inputs: t.Team.Inputs}
		if teamInputsFile(t.Team) != nil {
			p.Team.Inputs, p.Team.InputsFile = nil, runInputPath(teamInputsPath, t.Checkout != nil)
			parts = append(parts, teamInputsFileInstructions)
		} else if len(t.Team.Inputs) > 0 {
			parts = append(parts, teamInputsInstructions)
		}
	}
	if t.Checkout != nil && t.GitHub != nil {
		instructions := teamCheckoutInstructions
		if slices.ContainsFunc(t.Delivers, func(d agentstore.Delivery) bool { return d.Type == api.AgentDeliveryGitHubPullRequest }) {
			instructions = teamResultCheckoutInstructions
		}
		parts = append(parts, fmt.Sprintf(instructions, t.GitHub.Number, t.GitHub.Repository, t.Checkout.Commit))
		if slices.ContainsFunc(t.Task.Files, func(f agentstore.MissionFile) bool { return f.Name == api.AgentRepositoryChangesFile }) {
			parts = append(parts, teamChangesInstructions)
		}
	}
	if fields := deliveredText(t.Delivers); fields != "" {
		parts = append(parts, fmt.Sprintf(teamDeliverInstructions, fields))
	}
	if plan := t.Task.Plan; plan != nil {
		p.Plan = &taskPromptPlan{MaxTasks: plan.MaxTasks, Agents: t.Members}
		parts = append(parts, teamPlanInstructions)
	}
	if t.Task.Reviews != 0 && t.Task.Approve != nil {
		p.Checks, p.Approve = t.Task.Reviews, t.Task.Approve
		parts = append(parts, fmt.Sprintf(teamCheckInstructions, t.Task.Reviews, t.Task.Approve.Pointer, approveText(*t.Task.Approve)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(parts, "\n\n")
}

// deliveredText names the result's fields that are sent as text. agentd
// describes the objects of the other GitHub deliveries.
func deliveredText(deliveries []agentstore.Delivery) string {
	var out []string
	for _, d := range deliveries {
		field := cmp.Or(d.Field, api.AgentDeliveryFieldFor(d.Type))
		switch d.Type {
		case api.AgentDeliveryGitHubComment:
			out = append(out, fmt.Sprintf("%q, a comment on the pull request", field))
		case api.AgentDeliveryEmail:
			out = append(out, fmt.Sprintf("%q, an email", field))
		}
	}
	return strings.Join(out, "; ")
}

func approveText(e api.AgentTestExpect) string {
	switch {
	case len(e.Equals) > 0:
		return "is " + string(e.Equals)
	case e.Contains != "":
		return fmt.Sprintf("contains %q", e.Contains)
	case e.Exists != nil && !*e.Exists:
		return "is absent"
	}
	return "is present"
}
