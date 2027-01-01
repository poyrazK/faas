package agents

// ADR-20261218143724 slice 1a. The tool arguments never carry a mission ID:
// a thread acts on the mission it belongs to.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	toolStartMission       = "gregale_start_mission"
	toolGetMission         = "gregale_get_mission"
	toolGetMissionTimeline = "gregale_get_mission_timeline"
	toolFinishMission      = "gregale_finish_mission"
	toolCancelMission      = "gregale_cancel_mission"
)

type missionStore interface {
	StartMission(context.Context, agentstore.MissionStart, time.Time) (agentstore.MissionView, error)
	MissionFor(context.Context, agentstore.EventOwner, time.Time) (agentstore.MissionView, error)
	MissionThreadOpen(ctx context.Context, endpointID, threadID string, now time.Time) (member, open bool, err error)
	CloseMission(context.Context, agentstore.EventOwner, string, time.Time) (agentstore.MissionView, error)
	MissionTimeline(context.Context, agentstore.EventOwner, int64, int) ([]agentstore.MissionEvent, error)
	SweepMissions(context.Context, time.Time) error
}

var _ missionStore = (*agentstore.Store)(nil)

// missionStore is nil until the platform flag check is wired, so a host
// without it neither lists nor runs the tools.
func (h *Handler) missionStore() missionStore {
	if h.MissionsReleased == nil {
		return nil
	}
	s, _ := h.Store.(missionStore)
	return s
}

func missionTools() []rapTool {
	limit := func(max int, def int, what string) map[string]any {
		return map[string]any{"type": "integer", "minimum": 1, "maximum": max, "description": fmt.Sprintf("%s, default %d", what, def)}
	}
	none := map[string]any{}
	return []rapTool{
		objectTool(toolStartMission, "Start a mission with this thread as its root. Handoffs from this thread, and from every thread that receives one, join the mission and count against its limits. So do jobs, Run tasks, pipelines and sandbox sessions a member starts, and a worker thread that claims a member's job joins. A thread belongs to at most one mission.", map[string]any{
			"title":          map[string]any{"type": "string", "minLength": 1, "maxLength": api.AgentMissionTitleMaxBytes, "description": "What the mission is for. Never include secrets."},
			"budget_cents":   map[string]any{"type": "integer", "minimum": 1, "maximum": api.AgentMissionMaxBudgetCents, "description": "Spend in US cents after which new work waits for a person to raise the budget. Counts Run model spend and VM time, sandbox VM time, Run task and pipeline compute, and AI gateway calls tagged with the mission's ai_tag."},
			"max_depth":      limit(api.AgentMissionMaxDepth, api.AgentMissionDefaultDepth, "Longest chain of handoffs below this thread"),
			"max_threads":    limit(api.AgentMissionMaxThreads, api.AgentMissionDefaultThreads, "Threads working at once, this one included"),
			"max_handoffs":   limit(api.AgentMissionMaxHandoffs, api.AgentMissionDefaultHandoffs, "Handoffs over the mission's life"),
			"max_jobs":       limit(api.AgentMissionMaxJobs, api.AgentMissionDefaultJobs, "Jobs, Run tasks, pipelines and sandbox sessions over the mission's life"),
			"allow_revisits": map[string]any{"type": "boolean", "description": "Allow a handoff to an agent already earlier in the same chain. Off by default, which stops A to B to A loops."},
			"expires_in":     map[string]any{"type": "string", "description": "Duration in whole seconds up to 720h, default 72h. Open work is cancelled when it passes."},
		}, "title", "budget_cents"),
		objectTool(toolGetMission, "Show this thread's mission: state, limits, depth, counts, budget and recorded spend. Send ai_tag in X-Gregale-AI-Tags on AI gateway calls so they count toward the budget.", none),
		objectTool(toolGetMissionTimeline, "Page the mission's events as its root thread. Pass next_after as after to continue.", map[string]any{
			"after": map[string]any{"type": "integer", "minimum": 0},
		}),
		objectTool(toolFinishMission, "Finish the mission as its root thread. Open handoffs are cancelled, started jobs, runs and sandbox sessions are stopped, and no more work is admitted.", none),
		objectTool(toolCancelMission, "Cancel the mission as its root thread. Open handoffs are cancelled, started jobs, runs and sandbox sessions are stopped, and every member thread's further tool calls are refused.", none),
	}
}

type missionLimitsBody struct {
	MaxDepth      int  `json:"max_depth"`
	MaxThreads    int  `json:"max_threads"`
	MaxHandoffs   int  `json:"max_handoffs"`
	MaxJobs       int  `json:"max_jobs"`
	AllowRevisits bool `json:"allow_revisits"`
}

type missionBody struct {
	ID          string            `json:"mission_id"`
	Title       string            `json:"title"`
	State       string            `json:"state"`
	RootApp     string            `json:"root_app"`
	Root        bool              `json:"root"`
	Depth       int               `json:"depth"`
	Limits      missionLimitsBody `json:"limits"`
	LiveThreads int               `json:"live_threads"`
	Handoffs    int               `json:"handoffs"`
	Jobs        int               `json:"jobs"`
	CreatedAt   time.Time         `json:"created_at"`
	DeadlineAt  time.Time         `json:"deadline_at"`
	FinishedAt  time.Time         `json:"finished_at,omitzero"`
	BudgetCents int64             `json:"budget_cents"`
	SpentCents  int64             `json:"spent_cents"`
	Reached     bool              `json:"budget_reached"`
	AITag       string            `json:"ai_tag"`
}

// outsideMissionBody is what an outside member (slice 3b) sees: an opaque
// per-member reference, never the mission ID, title, limits or costs.
type outsideMissionBody struct {
	Ref     string `json:"mission_ref"`
	State   string `json:"state"`
	Depth   int    `json:"depth"`
	Outside bool   `json:"outside"`
}

func missionJSON(v agentstore.MissionView) ([]byte, error) {
	if v.Outside {
		return json.Marshal(outsideMissionBody{Ref: v.Ref, State: v.State, Depth: v.Depth, Outside: true})
	}
	l := v.Limits
	return json.Marshal(missionBody{ID: v.ID, Title: v.Title, State: v.State, RootApp: v.RootApp, Root: v.Root, Depth: v.Depth,
		Limits:      missionLimitsBody{MaxDepth: l.MaxDepth, MaxThreads: l.MaxThreads, MaxHandoffs: l.MaxHandoffs, MaxJobs: l.MaxJobs, AllowRevisits: l.AllowRevisits},
		LiveThreads: v.LiveThreads, Handoffs: v.Handoffs, Jobs: v.Jobs, CreatedAt: v.CreatedAt, DeadlineAt: v.DeadlineAt, FinishedAt: v.FinishedAt,
		BudgetCents: v.BudgetCents, SpentCents: v.SpentMillicents / api.MillicentsPerCent, Reached: v.BudgetReached, AITag: agentstore.MissionAITag(v.ID)})
}

var errMissionArgs = errors.New("invalid mission arguments")

func missionTitle(text string) (string, error) {
	title := strings.TrimSpace(text)
	if title == "" || len(title) > api.AgentMissionTitleMaxBytes || !utf8.ValidString(title) || strings.ContainsRune(title, 0) {
		return "", fmt.Errorf("%w: title must be 1-%d bytes of text", errMissionArgs, api.AgentMissionTitleMaxBytes)
	}
	return title, nil
}

func parseMissionStart(inv rapInvocation, owner agentstore.EventOwner) (agentstore.MissionStart, error) {
	var args struct {
		Title         string `json:"title"`
		BudgetCents   int64  `json:"budget_cents"`
		MaxDepth      *int   `json:"max_depth"`
		MaxThreads    *int   `json:"max_threads"`
		MaxHandoffs   *int   `json:"max_handoffs"`
		MaxJobs       *int   `json:"max_jobs"`
		AllowRevisits bool   `json:"allow_revisits"`
		ExpiresIn     string `json:"expires_in"`
	}
	in := agentstore.MissionStart{Owner: owner, CallID: inv.ID}
	if !eventArgs(inv.Arguments, &args) {
		return in, fmt.Errorf("%w: supply a title and budget_cents, and optionally max_depth, max_threads, max_handoffs, max_jobs, allow_revisits and expires_in", errMissionArgs)
	}
	if args.BudgetCents < 1 || args.BudgetCents > api.AgentMissionMaxBudgetCents {
		return in, fmt.Errorf("%w: budget_cents is required, 1-%d", errMissionArgs, api.AgentMissionMaxBudgetCents)
	}
	in.BudgetCents = args.BudgetCents
	title, err := missionTitle(args.Title)
	if err != nil {
		return in, err
	}
	pick := func(v *int, def, max int, name string) (int, error) {
		if v == nil {
			return def, nil
		}
		if *v < 1 || *v > max {
			return 0, fmt.Errorf("%w: %s must be 1-%d", errMissionArgs, name, max)
		}
		return *v, nil
	}
	l := agentstore.MissionLimits{AllowRevisits: args.AllowRevisits}
	if l.MaxDepth, err = pick(args.MaxDepth, api.AgentMissionDefaultDepth, api.AgentMissionMaxDepth, "max_depth"); err != nil {
		return in, err
	}
	if l.MaxThreads, err = pick(args.MaxThreads, api.AgentMissionDefaultThreads, api.AgentMissionMaxThreads, "max_threads"); err != nil {
		return in, err
	}
	if l.MaxHandoffs, err = pick(args.MaxHandoffs, api.AgentMissionDefaultHandoffs, api.AgentMissionMaxHandoffs, "max_handoffs"); err != nil {
		return in, err
	}
	if l.MaxJobs, err = pick(args.MaxJobs, api.AgentMissionDefaultJobs, api.AgentMissionMaxJobs, "max_jobs"); err != nil {
		return in, err
	}
	seconds, err := lockDuration(args.ExpiresIn, api.AgentMissionDefaultSeconds, 1, api.AgentMissionMaxSeconds)
	if err != nil {
		return in, fmt.Errorf("%w: expires_in: %w", errMissionArgs, err)
	}
	in.Title, in.Limits, in.Lifetime = title, l, time.Duration(seconds)*time.Second
	return in, nil
}

func (h *Handler) missionTool(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "App credential required", "Missions require the owning app credential")
	}
	store := h.missionStore()
	if store == nil {
		return api.ErrCapacity("missions unavailable")
	}
	if !inv.validToolCallIDs() {
		return api.ErrValidation("mission tool IDs exceed the 512-byte encoding budget or contain a NUL")
	}
	switch released, err := h.missionsReleased(ctx, g, caller); {
	case err != nil:
		return api.ErrCapacity("could not check whether missions are released")
	case !released:
		return h.answerTool(ctx, g, inv, "Missions are not available for this account yet.")
	}
	revoked, _, err := h.Revocations.CallbacksRevokedAt(ctx, g.EndpointID, g.ThreadID)
	if err != nil {
		return api.ErrCapacity("could not check thread revocation")
	}
	if !g.IssuedAt.After(revoked) {
		return errCallbackGone
	}
	owner := agentstore.EventOwner{AccountID: g.AccountID, EndpointID: g.EndpointID, ThreadID: g.ThreadID,
		IssuerOrg: g.IssuerOrgID, IssuerAccount: g.IssuerAccountID, IssuerRevision: g.IssuerOrgVersion, RevokedBefore: revoked}
	if inv.Operation == toolGetMissionTimeline {
		return h.missionTimeline(ctx, g, inv, caller, store, owner)
	}
	v, err := h.doMission(ctx, store, owner, inv)
	if err != nil {
		return h.missionError(ctx, g, inv, caller, err)
	}
	body, err := missionJSON(v)
	if err != nil {
		return api.ErrCapacity("could not encode mission")
	}
	return h.answerTool(privateInbox(ctx, g), g, inv, string(body))
}

func (h *Handler) doMission(ctx context.Context, store missionStore, owner agentstore.EventOwner, inv rapInvocation) (agentstore.MissionView, error) {
	now := h.now().UTC().Truncate(time.Microsecond)
	if inv.Operation == toolStartMission {
		in, err := parseMissionStart(inv, owner)
		if err != nil {
			return agentstore.MissionView{}, err
		}
		return store.StartMission(ctx, in, now)
	}
	if !eventArgs(inv.Arguments, &struct{}{}) {
		return agentstore.MissionView{}, fmt.Errorf("%w: this tool takes no arguments", errMissionArgs)
	}
	switch inv.Operation {
	case toolFinishMission:
		return store.CloseMission(ctx, owner, agentstore.MissionFinished, now)
	case toolCancelMission:
		return store.CloseMission(ctx, owner, agentstore.MissionCancelled, now)
	}
	return store.MissionFor(ctx, owner, now)
}

func (h *Handler) missionTimeline(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller, store missionStore, owner agentstore.EventOwner) *api.Problem {
	var args struct {
		After int64 `json:"after"`
	}
	if !eventArgs(inv.Arguments, &args) || args.After < 0 {
		return h.answerTool(ctx, g, inv, errMissionArgs.Error()+": after must be a sequence number from next_after")
	}
	events, err := store.MissionTimeline(ctx, owner, args.After, api.AgentMissionTimelinePageSize+1)
	if err != nil {
		return h.missionError(ctx, g, inv, caller, err)
	}
	ctx = privateInbox(ctx, g)
	// Shrink the page until the encoded RAP envelope fits. Only advance the
	// cursor past events actually delivered.
	more := len(events) > api.AgentMissionTimelinePageSize
	for n := min(len(events), api.AgentMissionTimelinePageSize); n >= 0; n-- {
		page := struct {
			Events []agentstore.MissionEvent `json:"events"`
			Next   int64                     `json:"next_after,omitempty"`
		}{Events: events[:n]}
		if n > 0 && (more || n < len(events)) {
			page.Next = events[n-1].Seq
		}
		if n == 0 && len(events) > 0 {
			break
		}
		body, err := json.Marshal(page)
		if err != nil {
			return api.ErrCapacity("could not encode mission timeline")
		}
		if _, problem := toolResultPost(g, inv, string(body)); problem == nil {
			return h.answerTool(ctx, g, inv, string(body))
		}
	}
	return api.ErrCapacity("mission timeline exceeds callback size")
}

func (h *Handler) missionError(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller, err error) *api.Problem {
	var limit *agentstore.LimitError
	switch {
	case errors.Is(err, agentstore.ErrNotFound) && inv.Operation == toolStartMission:
		return h.answerTool(ctx, g, inv, "This thread's endpoint or app is not available for missions")
	case errors.Is(err, agentstore.ErrNotFound):
		return h.answerTool(ctx, g, inv, "This thread is not in a mission")
	case errors.Is(err, errMissionArgs), errors.Is(err, agentstore.ErrMissionMember), errors.Is(err, agentstore.ErrMissionNotRoot),
		errors.Is(err, agentstore.ErrMissionClosed), errors.Is(err, agentstore.ErrMissionConflict), errors.As(err, &limit):
		return h.answerTool(ctx, g, inv, err.Error())
	default:
		return h.problem(caller.Account, inv.Operation, err)
	}
}

// missionClosed reports whether the calling thread belongs to a mission
// that has ended. Its tool calls are then refused, except mission reads.
func (h *Handler) missionClosed(ctx context.Context, g CallbackToken, operation string) (bool, error) {
	store := h.missionStore()
	if store == nil || operation == toolGetMission || operation == toolGetMissionTimeline || operation == toolMissionRead {
		return false, nil
	}
	member, open, err := store.MissionThreadOpen(ctx, g.EndpointID, g.ThreadID, h.now())
	return member && !open, err
}

func (h *Handler) refuseClosedMission(ctx context.Context, g CallbackToken, inv rapInvocation, _ *CallbackCaller) *api.Problem {
	return h.answerTool(ctx, g, inv, agentstore.ErrMissionClosed.Error())
}

// MissionsReleasedFunc decides the missions platform flag for the account
// and the organization of the app that owns the thread's endpoint.
type MissionsReleasedFunc func(ctx context.Context, acct state.Account, appID string) bool

func (h *Handler) missionsReleased(ctx context.Context, g CallbackToken, caller *CallbackCaller) (bool, error) {
	endpoint, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, g.EndpointID)
	if err != nil {
		return false, err
	}
	return endpoint.AccountID == caller.Account.ID && h.MissionsReleased(ctx, caller.Account, endpoint.AppID), nil
}
