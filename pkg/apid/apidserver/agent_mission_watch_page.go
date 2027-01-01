package apidserver

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The mission page (ADR-20261225073835 slice 4) shows a mission's tasks, who
// holds them, its open questions, files and spend to the people who may read
// it, and lets those who may work on it answer. It is on the
// session-authenticated /cli-auth surface beside the budget review page. An
// answer approves nothing, so it needs no recent sign-in.

const agentMissionWatchPurpose = "agent-mission-watch"

// missionPageRefresh is how often the page loads again while nobody is asked
// anything; a form would lose what someone typed.
const missionPageRefresh = 15 * time.Second

type missionPageStore interface {
	MissionOverview(ctx context.Context, id string, a agentstore.MissionActor, now time.Time) (agentstore.MissionOverview, error)
	ChangeMissionTask(ctx context.Context, id string, a agentstore.MissionActor, in agentstore.TaskChangeRequest, now time.Time) (agentstore.MissionTask, error)
}

var _ missionPageStore = (*agentstore.Store)(nil)

func (s *server) missionPageURL(id string) string {
	return strings.TrimRight(s.cliAuthURLBase, "/") + missionPagePath(id)
}

func missionPagePath(id string) string { return cliAuthPath + "?mission=" + url.QueryEscape(id) }

type missionPage struct {
	store missionPageStore
	acct  state.Account
	actor agentstore.MissionActor
	seen  agentstore.MissionOverview
}

// readableMission loads a mission the signed-in person may read. Every
// refusal reads the same, so the page never shows that a mission exists.
func (h *cliAuthHandlers) readableMission(r *http.Request, id string) (missionPage, string) {
	acct, ok := AccountFrom(r.Context())
	if !ok || acct.ID == "" {
		return missionPage{}, "Sign in to Gregale to see this mission."
	}
	unavailable := "This mission is unavailable for the signed-in account."
	if h.srv.agentAPI == nil || !h.srv.platformFlagFor(platformflags.AgentMissions, flagSubject(r, acct)) || !h.srv.platformFlagFor(platformflags.AgentMissionTasks, flagSubject(r, acct)) {
		return missionPage{}, unavailable
	}
	store, ok := h.srv.agentAPI.Store.(missionPageStore)
	if !ok {
		return missionPage{}, unavailable
	}
	p := missionPage{store: store, acct: acct, actor: agentstore.MissionActor{AccountID: acct.ID, Person: true}}
	var err error
	if p.seen, err = store.MissionOverview(r.Context(), id, p.actor, time.Now()); err != nil {
		if !errors.Is(err, agentstore.ErrNotFound) {
			h.srv.log.Error("agent mission page", "mission_id", id, "err", err)
		}
		return missionPage{}, unavailable
	}
	return p, ""
}

// withMissionPage serves the mission page beside the other pages of the path.
// It updates by itself, so its requests have a limit of their own and don't
// use up the few sign-in attempts of an address. A request that names a
// mission gets nothing but the mission page.
func (h *cliAuthHandlers) withMissionPage(others http.Handler) http.Handler {
	cfg := middleware.AuthLimitConfig{MaxFailures: api.AgentMissionPageRequestsPerMinute, CountStatuses: []int{middleware.CountEveryAttempt}, Log: h.log}
	page := middleware.AuthLimitWithLimiter(cfg, middleware.NewLimiter(cfg))(h.srv.dashboardChain(h.srv.sessionAuth(http.HandlerFunc(h.renderMissionPage))))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("mission") {
			page.ServeHTTP(w, r)
			return
		}
		others.ServeHTTP(w, r)
	})
}

func (h *cliAuthHandlers) renderMissionPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	q := r.URL.Query()
	p, problem := h.readableMission(r, q.Get("mission"))
	if problem != "" {
		h.renderMission(w, r, map[string]any{"Error": problem})
		return
	}
	if q.Has("file") {
		number, _ := strconv.Atoi(q.Get("task"))
		h.srv.agentAPI.ServeMissionFile(w, r, p.acct, p.actor, p.seen.ID, number, q.Get("file"))
		return
	}
	h.renderReadableMission(w, r, p, http.StatusOK, "")
}

func (h *cliAuthHandlers) renderReadableMission(w http.ResponseWriter, r *http.Request, p missionPage, status int, problem string) {
	data := missionPageData(p.seen)
	data["Account"], data["Problem"] = p.acct.Email, problem
	if data["Asks"] == true {
		csrf, err := middleware.IssueForAuthenticated(h.srv.sessions, agentMissionWatchPurpose, p.acct.ID+":"+p.seen.ID)
		if err != nil {
			renderProblem(w, h.log, err)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: middleware.CookieNameAuthenticated, Value: csrf, Path: "/", HttpOnly: true, Secure: h.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(api.AgentApprovalTTL.Seconds())})
		data["CSRFToken"] = csrf
	}
	w.WriteHeader(status)
	h.renderMission(w, r, data)
}

type missionPageFile struct{ Name, Size, Author, URL string }

type missionPageTask struct {
	agentstore.MissionTask
	Holder string
	Files  []missionPageFile
}

func missionPageData(m agentstore.MissionOverview) map[string]any {
	open := m.State == agentstore.MissionOpen
	asks := open && m.Works && len(m.Questions) > 0
	tasks := make([]missionPageTask, 0, len(m.Tasks))
	counts := map[string]int{}
	for _, t := range m.Tasks {
		row := missionPageTask{MissionTask: t, Holder: t.ClaimedBy}
		if row.Holder == "" && t.Assignee != "" && t.FinishedAt.IsZero() {
			row.Holder = "for " + t.Assignee
		}
		for _, f := range m.Files {
			if f.Task == t.Number {
				row.Files = append(row.Files, missionPageFile{f.Name, api.FileSizeText(f.Bytes), f.Author,
					missionPagePath(m.ID) + "&task=" + strconv.Itoa(f.Task) + "&file=" + url.QueryEscape(f.Name)})
			}
		}
		counts[t.State]++
		tasks = append(tasks, row)
	}
	var states []string
	for _, s := range api.AgentMissionTaskStates {
		if n := counts[s]; n > 0 {
			states = append(states, strconv.Itoa(n)+" "+s)
		}
	}
	data := map[string]any{"ID": m.ID, "Title": m.Title, "State": m.State, "StartedBy": cmp.Or(m.StartedBy, m.RootApp), "Deadline": m.DeadlineAt.UTC().Format(time.RFC1123),
		"Spent": usdText(api.CentsCeil(m.SpentMillicents)), "Budget": usdText(m.BudgetCents), "Tasks": tasks, "MoreTasks": m.MoreTasks, "Counts": strings.Join(states, ", "),
		"Participants": m.Participants, "Questions": m.Questions, "Recent": m.Recent, "Asks": asks, "Open": open}
	if m.ReportedMillicents > 0 {
		data["Reported"] = usdText(api.CentsCeil(m.ReportedMillicents))
	}
	if open && m.BudgetReached {
		data["BudgetReached"] = true
		if m.Manages {
			data["ReviewURL"] = cliAuthPath + "?agent_mission=" + url.QueryEscape(m.ID)
		}
	}
	if open && !asks {
		data["Refresh"] = int(missionPageRefresh.Seconds())
		// A refused answer is shown at a URL without the mission.
		data["RefreshURL"] = missionPagePath(m.ID)
	}
	return data
}

func (h *cliAuthHandlers) postMissionPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	p, problem := h.readableMission(r, r.PostForm.Get("mission"))
	if problem == "" && middleware.VerifyAuthenticated(h.srv.sessions, r, agentMissionWatchPurpose, p.acct.ID+":"+p.seen.ID) != nil {
		problem = "The form is invalid or expired. Reload the mission page."
	}
	if problem != "" {
		w.WriteHeader(http.StatusForbidden)
		h.renderMission(w, r, map[string]any{"Error": problem})
		return
	}
	number, _ := strconv.Atoi(r.PostForm.Get("task"))
	// The task may wait on another question by now.
	question, _ := strconv.ParseInt(r.PostForm.Get("question"), 10, 64)
	asked := slices.ContainsFunc(p.seen.Questions, func(q agentstore.MissionTaskMessage) bool { return q.Task == number && q.Seq == question })
	if !asked {
		h.renderReadableMission(w, r, p, http.StatusConflict, "That question was already answered. Nothing was changed.")
		return
	}
	_, err := p.store.ChangeMissionTask(r.Context(), p.seen.ID, p.actor, agentstore.TaskChangeRequest{Number: number, Action: agentstore.TaskDoAnswer, Text: r.PostForm.Get("answer"), Question: question}, time.Now())
	switch {
	case err == nil:
		http.Redirect(w, r, missionPagePath(p.seen.ID), http.StatusSeeOther)
	case errors.Is(err, agentstore.ErrMissionInput):
		h.renderReadableMission(w, r, p, http.StatusBadRequest, "Write an answer of at most "+strconv.Itoa(api.AgentMissionTaskMessageMaxChars)+" characters.")
	case errors.Is(err, agentstore.ErrMissionReadOnly):
		h.renderReadableMission(w, r, p, http.StatusForbidden, "Your role in the organization can read this mission but not answer.")
	case errors.Is(err, agentstore.ErrTaskState), errors.Is(err, agentstore.ErrMissionClosed):
		h.renderReadableMission(w, r, p, http.StatusConflict, "The task or the mission changed meanwhile. Nothing was changed.")
	default:
		h.log.Error("agent mission answer", "mission_id", p.seen.ID, "err", err)
		h.renderReadableMission(w, r, p, http.StatusInternalServerError, "Gregale could not record the answer. Try again.")
	}
}

func (h *cliAuthHandlers) renderMission(w http.ResponseWriter, r *http.Request, data map[string]any) {
	page := dashboard.Page{Title: "Agent mission", Body: "agent_mission", Data: data}
	if err := dashboard.Render(w, h.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, h.log, err)
	}
}
