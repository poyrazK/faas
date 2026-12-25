// adr: 20261225110748 §5 — without any alert rule, an account gets one email
// when a scheduled agent fails or misses a time and one when it works again.
package agentschedulenotify_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentschedulenotify"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// store keeps health as agent_schedule_health does.
type store struct {
	schedules []state.AgentSchedule
	health    map[string]state.AgentScheduleHealth
	account   state.Account
	pages     int
}

func (s *store) ListAgentSchedules(_ context.Context, f state.AgentScheduleFilter) ([]state.AgentSchedule, error) {
	s.pages++
	var out []state.AgentSchedule
	for _, row := range s.schedules {
		if after := row.AgentID > f.AfterAgentID || row.AgentID == f.AfterAgentID && row.WorkflowName > f.AfterWorkflowName; after && len(out) < f.Limit {
			out = append(out, row)
		}
	}
	return out, nil
}

func (s *store) AgentScheduleHealth(_ context.Context, ids []string) (map[string]state.AgentScheduleHealth, error) {
	out := map[string]state.AgentScheduleHealth{}
	for _, id := range ids {
		if h, ok := s.health[id]; ok {
			out[id] = h
		}
	}
	return out, nil
}

func (s *store) RecordAgentScheduleState(_ context.Context, h state.AgentScheduleHealth) (bool, error) {
	old := s.health[h.AgentID]
	if old.State == h.State {
		return false, nil
	}
	h.StoppedNoticeAt, h.Attempts = old.StoppedNoticeAt, 0
	s.health[h.AgentID] = h
	return true, nil
}

func (s *store) ClaimAgentScheduleNotice(_ context.Context, h state.AgentScheduleHealth, now, _ time.Time) (bool, error) {
	cur := s.health[h.AgentID]
	return cur.State == h.State && cur.Notice == state.AgentScheduleNoticePending && !cur.DueAt.After(now), nil
}

func (s *store) FinishAgentScheduleNotice(_ context.Context, h state.AgentScheduleHealth, notice string, now, dueAt time.Time) error {
	cur := s.health[h.AgentID]
	if cur.State != h.State || !cur.ChangedAt.Equal(h.ChangedAt) {
		return errors.New("finished another change")
	}
	cur.Notice, cur.DueAt, cur.Attempts = notice, dueAt, cur.Attempts+1
	if cur.State == state.AgentSchedulesStopped && notice == state.AgentScheduleNoticeSent {
		cur.StoppedNoticeAt = now
	}
	s.health[h.AgentID] = cur
	return nil
}

func (s *store) AccountByID(context.Context, string) (state.Account, error) {
	if s.account.ID == "" {
		return state.Account{}, state.ErrNotFound
	}
	return s.account, nil
}

type mailer struct {
	err  error
	sent []string
	keys map[string]bool
}

func (m *mailer) SendEmail(_ context.Context, to, subject, body, key string) error {
	if m.err != nil {
		return m.err
	}
	if m.keys[key] {
		return fmt.Errorf("key %s reused", key)
	}
	m.keys[key] = true
	m.sent = append(m.sent, to+"|"+subject+"|"+body)
	return nil
}

func clock(hhmm string) time.Time {
	at, err := time.Parse("2006-01-02 15:04", "2026-12-25 "+hhmm)
	if err != nil {
		panic(err)
	}
	return at
}

type world struct {
	t        *testing.T
	store    *store
	mail     *mailer
	notifier *agentschedulenotify.Notifier
	now      time.Time
	outcomes []string
}

func newWorld(t *testing.T, schedules ...state.AgentSchedule) *world {
	verified := clock("00:00")
	w := &world{t: t, mail: &mailer{keys: map[string]bool{}},
		store: &store{schedules: schedules, health: map[string]state.AgentScheduleHealth{},
			account: state.Account{ID: "acct", Email: "owner@example.com", EmailVerifiedAt: &verified}}}
	w.notifier = &agentschedulenotify.Notifier{Store: w.store, Mail: w.mail, Now: func() time.Time { return w.now },
		Outcome: func(o string) { w.outcomes = append(w.outcomes, o) }}
	return w
}

// at runs one pass and returns the emails it sent.
func (w *world) at(hhmm string) []string {
	w.t.Helper()
	w.now = clock(hhmm)
	before := len(w.mail.sent)
	if err := w.notifier.RunOnce(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	return w.mail.sent[before:]
}

func (w *world) wantNone(hhmm, what string) {
	w.t.Helper()
	if sent := w.at(hhmm); len(sent) != 0 {
		w.t.Fatalf("%s: sent %q", what, sent)
	}
}

func (w *world) wantOne(hhmm, what string, parts ...string) {
	w.t.Helper()
	sent := w.at(hhmm)
	if len(sent) != 1 {
		w.t.Fatalf("%s: sent %d emails", what, len(sent))
	}
	for _, part := range parts {
		if !strings.Contains(sent[0], part) {
			w.t.Fatalf("%s: email lacks %q:\n%s", what, part, sent[0])
		}
	}
}

// ran and failed make the schedule's newest finished run a success or not.
func (s *store) ran(i int, hhmm string) {
	s.schedules[i].SucceededRunAt, s.schedules[i].SucceededAt = clock(hhmm), clock(hhmm).Add(time.Minute)
	s.schedules[i].EndedAt, s.schedules[i].EndedUnsuccessful = clock(hhmm).Add(time.Minute), false
}

func (s *store) failed(i int, hhmm string) {
	s.schedules[i].EndedAt, s.schedules[i].EndedUnsuccessful = clock(hhmm).Add(time.Minute), true
	s.schedules[i].FailedRunID, s.schedules[i].FailedRunState, s.schedules[i].FailedCode = "run-1", "failed", "harness_failed"
	s.schedules[i].EndedWorkflowRunID = "wf-1"
}

func hourly(agent, workflow string) state.AgentSchedule {
	return state.AgentSchedule{AgentID: agent, AgentName: "report", AccountID: "acct", AppID: "app-1", AppSlug: "shop", WorkflowName: workflow,
		Schedule: "0 * * * *", Timezone: "Europe/Istanbul", Since: clock("00:30"), Timeout: 5 * time.Minute, Released: true, Plan: api.PlanPro,
		Status: state.WorkflowScheduleStarted, SucceededRunAt: clock("01:00"), SucceededAt: clock("01:01"), EndedAt: clock("01:01")}
}

func TestOneEmailPerChange(t *testing.T) {
	w := newWorld(t, hourly("a", "w"))
	w.wantNone("01:10", "a working agent")
	w.store.failed(0, "02:00")
	w.wantOne("02:05", "the first failure", "owner@example.com|Agent report failed on its schedule|", "agent report in app shop failed at 2026-12-25 02:01 UTC",
		"Reason: harness_failed.", "0 * * * * (Europe/Istanbul)", "Last success:      2026-12-25 01:01 UTC", "gregale workflow status wf-1",
		"gregale workflow schedule history --app shop")
	w.wantNone("02:10", "the same failure")
	w.store.failed(0, "03:00")
	w.wantNone("03:05", "another failure")
	w.store.ran(0, "04:00")
	w.wantOne("04:05", "a success", "Agent report works again|", "works on its schedule again", "Last success:      2026-12-25 04:01 UTC")
	w.wantNone("04:10", "still working")
}

func TestStoppedEmailsAreSpaced(t *testing.T) {
	w := newWorld(t, hourly("a", "w"))
	w.store.failed(0, "02:00")
	w.wantOne("02:05", "the first stop")
	w.store.ran(0, "03:00")
	w.wantOne("03:05", "works again")

	w.store.failed(0, "04:00")
	w.wantNone("04:05", "a second stop within six hours")
	w.store.ran(0, "05:00")
	w.wantNone("05:05", "a recovery nobody heard the stop of")

	w.store.failed(0, "06:00")
	w.wantNone("06:05", "a third stop within six hours")
	w.store.failed(0, "08:00")
	w.wantOne("08:05", "still stopped six hours after the last email", "failed on its schedule")
}

func TestMissedSchedule(t *testing.T) {
	w := newWorld(t, hourly("a", "w"))
	w.store.schedules[0].Released = false
	w.wantNone("02:15", "a time that can still succeed")
	w.wantOne("02:20", "a missed time", "|Agent report missed its schedule|", "(1 missed)", "Reason: the app has no live release.")
	w.store.schedules[0].Released = true
	w.wantNone("02:30", "released, but not run yet")
	w.store.ran(0, "03:00")
	w.wantOne("03:05", "the next run", "works again")
}

// Only a success after the stop is a recovery: a cancelled run is not, and
// neither is a removed schedule.
func TestNoFalseRecovery(t *testing.T) {
	w := newWorld(t, hourly("a", "w"), hourly("a", "w-2"))
	w.store.failed(0, "02:00")
	w.wantOne("02:05", "one schedule of two")
	w.store.schedules[0].FailedRunState = "cancelled"
	w.store.schedules[0].Since = clock("01:30") // its only missed time is not due yet
	w.store.ran(1, "02:00")
	w.wantNone("02:10", "someone cancelled the next run")
	if got := w.store.health["a"].State; got != state.AgentSchedulesStopped {
		t.Fatalf("state %s", got)
	}
	w.store.schedules = w.store.schedules[1:]
	w.wantNone("02:15", "the schedule that stopped was removed")
	if got := w.store.health["a"]; got.State != state.AgentSchedulesWorking || got.Notice != state.AgentScheduleNoticeNone {
		t.Fatalf("health %+v", got)
	}
}

func TestEmailRetriesThenFails(t *testing.T) {
	w := newWorld(t, hourly("a", "w"))
	w.mail.err = errors.New("smtp down")
	w.store.failed(0, "02:00")
	for i := range 6 {
		w.wantNone(fmt.Sprintf("02:%02d", 5+i), "mail is down")
	}
	if got := strings.Join(w.outcomes, " "); got != "retry retry retry retry failed" {
		t.Fatalf("outcomes %q", got)
	}
	w.mail.err = nil
	w.store.ran(0, "03:00")
	w.wantNone("03:05", "a recovery nobody heard the stop of")
}

func TestWhoGetsNoEmail(t *testing.T) {
	stop := func(change func(*world)) *world {
		w := newWorld(t, hourly("a", "w"))
		w.store.failed(0, "02:00")
		change(w)
		w.wantNone("02:05", "no email")
		return w
	}
	for name, change := range map[string]func(*world){
		"no account":          func(w *world) { w.store.account = state.Account{} },
		"an unverified email": func(w *world) { w.store.account.EmailVerifiedAt = nil },
	} {
		if w := stop(change); w.store.health["a"].Notice != state.AgentScheduleNoticeSkipped {
			t.Errorf("%s: health %+v", name, w.store.health["a"])
		}
	}
	w := stop(func(w *world) { w.notifier.Allowed = func(context.Context, string, string) bool { return false } })
	if len(w.store.health) != 0 {
		t.Errorf("an agent whose account lost hosted agents: health %+v", w.store.health)
	}
	w.notifier.Allowed = nil
	w.wantOne("02:10", "hosted agents are back")
}

// An agent whose schedules span two pages is judged once, on all of them.
func TestPagesKeepAnAgentTogether(t *testing.T) {
	var schedules []state.AgentSchedule
	for i := range api.AgentScheduleCheckPage - 1 {
		schedules = append(schedules, hourly(fmt.Sprintf("a-%04d", i), "w"))
	}
	last := len(schedules)
	schedules = append(schedules, hourly("b", "w-1"), hourly("b", "w-2"), hourly("c", "w"))
	w := newWorld(t, schedules...)
	w.store.failed(last, "02:00")
	w.store.failed(last+1, "02:00")
	w.wantOne("02:05", "an agent on the page border", "2 of its 2 schedules have a problem")
	if w.store.pages != 2 || len(w.store.health) != 1 {
		t.Fatalf("pages %d, health %d", w.store.pages, len(w.store.health))
	}
}
