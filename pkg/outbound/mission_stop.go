package outbound

// adr: 20261225073835 §6 — a mission's model calls stop at its budget. A call
// belongs to a mission when it carries the mission's usage tag, or when it is
// made by a hosted run that works for the mission. apid records each open
// mission's spend about every 30 seconds; this only reads what it recorded.
import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// MissionStops tells whether a mission's model calls must stop.
type MissionStops interface {
	// TaggedMissionStop answers for a mission the account owns. The code is
	// empty while calls may go on, and for a mission of another account.
	TaggedMissionStop(ctx context.Context, accountID, missionID string) (code string, err error)
	// RunMissionStop answers for the mission a hosted run works for, if any.
	RunMissionStop(ctx context.Context, accountID, runID string) (code string, err error)
	// NoteRunStopped records what refused the run's latest model call. byTag
	// is set when only the call's tag named the mission, so the run doesn't
	// work for it.
	NoteRunStopped(ctx context.Context, accountID, runID, code string, byTag bool) error
}

// MissionModelStopEnabled decides the agent_mission_model_stop flag. It does
// not ask for agent_missions, which may be released by organization, because
// the gateway only knows the account. Without missions there is nothing to stop.
func MissionModelStopEnabled(flags *platformflags.Snapshot, accountID string, plan api.Plan) bool {
	return flags.Enabled(platformflags.AgentMissionModelStop, platformflags.Subject{AccountID: accountID, Plan: string(plan)})
}

// taggedMission is the mission a call's usage tags name, or empty.
func taggedMission(tags []string) string {
	for _, tag := range tags {
		if value, ok := strings.CutPrefix(tag, api.AgentMissionAITagKey+"="); ok {
			if id, err := uuid.Parse(value); err == nil {
				return id.String()
			}
		}
	}
	return ""
}

// admitMissionCall refuses a call that costs money when its mission reached
// its budget or ended. It lets the call through when it can't tell: the
// account's own caps still apply.
func (h *Handler) admitMissionCall(w http.ResponseWriter, r *http.Request, integration Integration, run *AgentRunIdentity,
	tags []string, metricID string) bool {
	if h.MissionStops == nil || h.MissionStopEnabled == nil {
		return true
	}
	mission := taggedMission(tags)
	if (mission == "" && run == nil) || !h.MissionStopEnabled(integration.AccountID, integration.AccountPlan) {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AgentMissionStopReadTimeoutMillis*time.Millisecond)
	defer cancel()
	code, byTag, err := h.missionStop(ctx, integration.AccountID, mission, run)
	if err != nil && h.Log != nil {
		h.Log.Warn("outbound: mission state unread", "integration_id", metricID, "refused", code != "", "err", err)
	}
	if code == "" {
		return true
	}
	if run != nil {
		h.noteRunStopped(r.Context(), integration.AccountID, run.RunID, code, byTag, metricID)
	}
	h.Metrics.ObserveRejection(metricID, code)
	w.Header().Set("X-Gregale-Outbound-Rejection", code)
	w.Header().Set(ShouldRetryHeader, "false")
	title := "The mission has ended, so its model calls are refused"
	if code == api.CodeAgentMissionBudgetReached {
		title = "The mission reached its budget; its model calls go on once a person raises it"
	}
	writeProblem(w, http.StatusForbidden, code, title, "")
	return false
}

// noteRunStopped keeps why the run was stopped, which decides how its end is
// explained and whether its task loses an attempt (ADR-20261224190100). The
// client may already have gone, so it doesn't share the request's time.
func (h *Handler) noteRunStopped(ctx context.Context, accountID, runID, code string, byTag bool, metricID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.AgentMissionStopNoteTimeoutMillis*time.Millisecond)
	defer cancel()
	if err := h.MissionStops.NoteRunStopped(ctx, accountID, runID, code, byTag); err != nil && h.Log != nil {
		h.Log.Error("outbound: a run's stopped call was not recorded", "integration_id", metricID, "run_id", runID, "err", err)
	}
}

// missionStop checks the run's own mission, then the tagged one. One failed
// read does not hide the other's answer.
func (h *Handler) missionStop(ctx context.Context, accountID, mission string, run *AgentRunIdentity) (code string, byTag bool, err error) {
	var runErr, tagErr error
	if run != nil {
		if code, runErr = h.MissionStops.RunMissionStop(ctx, accountID, run.RunID); code != "" {
			return code, false, runErr
		}
	}
	if mission != "" {
		code, tagErr = h.MissionStops.TaggedMissionStop(ctx, accountID, mission)
	}
	return code, code != "", errors.Join(runErr, tagErr)
}

// PostgresMissionStops reads mission state, at most
// api.AgentMissionStopCacheSeconds old.
type PostgresMissionStops struct {
	pool *pgxpool.Pool
	now  func() time.Time

	mu   sync.Mutex
	seen map[string]missionStopEntry
}

type missionStopEntry struct {
	code string
	at   time.Time
}

func NewPostgresMissionStops(pool *pgxpool.Pool) (*PostgresMissionStops, error) {
	if pool == nil {
		return nil, errors.New("outbound mission stops require a database pool")
	}
	return &PostgresMissionStops{pool: pool, now: time.Now, seen: map[string]missionStopEntry{}}, nil
}

// missionStopCode is a mission row's answer: ended wins over the budget.
const missionStopCode = `CASE WHEN mission.state <> 'open' OR mission.deadline_at <= now() THEN '` + api.CodeAgentMissionClosed + `'
		            WHEN mission.budget_reached_at IS NOT NULL THEN '` + api.CodeAgentMissionBudgetReached + `' ELSE '' END`

func (p *PostgresMissionStops) TaggedMissionStop(ctx context.Context, accountID, missionID string) (string, error) {
	return p.cached(ctx, "mission", accountID, missionID, `
		SELECT `+missionStopCode+` FROM agent_missions mission
		 WHERE mission.account_id = $1::uuid AND mission.id = $2::uuid`)
}

// RunMissionStop finds the run by the task claim that started it, or by the
// work an open mission's thread started, which for a member of a fan-out is
// the run that fans out. A mission that ended cancels that work itself.
func (p *PostgresMissionStops) RunMissionStop(ctx context.Context, accountID, runID string) (string, error) {
	return p.cached(ctx, "run", accountID, runID, `
		SELECT code FROM (
			SELECT `+missionStopCode+` AS code
			  FROM agent_mission_task_claims claim JOIN agent_missions mission ON mission.id = claim.mission_id
			 WHERE claim.run_id = $2::uuid AND mission.account_id = $1::uuid
			UNION ALL
			SELECT `+missionStopCode+`
			  FROM agent_missions mission JOIN agent_mission_work work ON work.mission_id = mission.id
			 WHERE mission.account_id = $1::uuid AND mission.state = 'open' AND work.kind = 'run'
			   AND ($2::uuid::text = ANY (work.refs)
			        OR (SELECT member.fanout_run_id::text FROM agent_run_fanout_members member WHERE member.run_id = $2::uuid) = ANY (work.refs))
		) stop ORDER BY code DESC LIMIT 1`)
}

func (p *PostgresMissionStops) cached(ctx context.Context, kind, accountID, id, query string) (string, error) {
	key, now := kind+"/"+accountID+"/"+id, p.now()
	p.mu.Lock()
	entry, ok := p.seen[key]
	p.mu.Unlock()
	if ok && now.Sub(entry.at) < api.AgentMissionStopCacheSeconds*time.Second {
		return entry.code, nil
	}
	var code string
	if err := p.pool.QueryRow(ctx, query, accountID, id).Scan(&code); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("read %s's mission state: %w", kind, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) >= api.AgentMissionStopCacheEntries {
		clear(p.seen)
	}
	p.seen[key] = missionStopEntry{code: code, at: now}
	return code, nil
}

func (p *PostgresMissionStops) NoteRunStopped(ctx context.Context, accountID, runID, code string, byTag bool) error {
	if byTag {
		code = api.AgentRunTaggedRefusalPrefix + code
	}
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO agent_run_ai_spend (run_id, account_id, refused_at, mission_refusal) VALUES ($1::uuid, $2::uuid, now(), $3)
		ON CONFLICT (run_id) DO UPDATE SET refused_at = now(), mission_refusal = excluded.mission_refusal,
		       model_error_outcome = NULL, model_error_message = NULL`, runID, accountID, code); err != nil {
		return fmt.Errorf("record the run's stopped call: %w", err)
	}
	return nil
}

// missionStoppable reports a call that costs money: a generation, a batch, or
// a realtime session. Reads and free writes go on.
func missionStoppable(plan *aiCallPlan, realtime realtimeMode) bool {
	return realtime != realtimeNone || (plan != nil && plan.endpoint.metered())
}

var _ MissionStops = (*PostgresMissionStops)(nil)
