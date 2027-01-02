// adr: 20261218143724
package agentapprovalnotify_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentapprovalnotify"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeNotices struct {
	due      []agentstore.MissionBudgetNotice
	finished map[string]string
	marked   int
}

func (f *fakeNotices) ClaimMissionBudgetNotices(context.Context, int, time.Duration, time.Time) ([]agentstore.MissionBudgetNotice, error) {
	out := f.due
	f.due = nil
	return out, nil
}

func (f *fakeNotices) MarkMissionBudgetNoticeChannels(context.Context, agentstore.MissionBudgetNotice, time.Time) error {
	f.marked++
	return nil
}

func (f *fakeNotices) FinishMissionBudgetNotice(_ context.Context, n agentstore.MissionBudgetNotice, st, _ string, _ time.Time) error {
	f.finished[n.MissionID] = st
	return nil
}

func (f *fakeNotices) RetryMissionBudgetNotice(context.Context, agentstore.MissionBudgetNotice, string, time.Time, int) error {
	return nil
}

type fakePeople struct {
	accounts map[string]state.Account
	members  []state.OrgMembership
	channels []state.NotificationChannel
}

func (f *fakePeople) AccountByID(_ context.Context, id string) (state.Account, error) {
	a, ok := f.accounts[id]
	if !ok {
		return a, state.ErrNotFound
	}
	return a, nil
}

func (f *fakePeople) ListOrgMembers(context.Context, string) ([]state.OrgMembership, error) {
	return f.members, nil
}

func (f *fakePeople) NotificationChannelsForAgentApproval(context.Context, string, string) ([]state.NotificationChannel, error) {
	return f.channels, nil
}

type missionChannels struct{ msgs []alertchannels.Message }

func (f *missionChannels) SendToChannels(_ context.Context, _ []state.NotificationChannel, m alertchannels.Message, _ time.Time) (int, int) {
	f.msgs = append(f.msgs, m)
	return 1, 1
}

func TestMissionBudgetNotices(t *testing.T) {
	verified := time.Unix(1_800_000_000, 0)
	people := &fakePeople{accounts: map[string]state.Account{
		"owner":  {ID: "owner", Email: "owner@example.test", EmailVerifiedAt: &verified},
		"admin":  {ID: "admin", Email: "admin@example.test", EmailVerifiedAt: &verified},
		"member": {ID: "member", Email: "member@example.test", EmailVerifiedAt: &verified},
	}, members: []state.OrgMembership{{AccountID: "owner", Role: state.OrgRoleOwner}, {AccountID: "admin", Role: state.OrgRoleAdmin},
		{AccountID: "member", Role: state.OrgRoleDeveloper}}, channels: []state.NotificationChannel{{ID: "c1"}}}
	notices := &fakeNotices{finished: map[string]string{}, due: []agentstore.MissionBudgetNotice{
		{MissionID: "m1", AccountID: "acct", OrgID: "org", Title: "Research", ReviewURL: "https://x/cli-auth?agent_mission=m1",
			BudgetCents: 500, SpentMillicents: 512000, WaitingCalls: 2, Waiting: true},
		{MissionID: "m2", AccountID: "acct", OrgID: "org", Title: "Raised", ReviewURL: "https://x/r", BudgetCents: 100},
	}}
	mail, channels := &fakeMailer{}, &missionChannels{}
	n := &agentapprovalnotify.MissionNotifier{Notices: notices, People: people, Mail: mail, Channels: channels}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := mail.take()
	if len(sent) != 2 || notices.finished["m1"] != agentstore.MissionNoticeSent || notices.finished["m2"] != agentstore.MissionNoticeSkipped {
		t.Fatalf("sent %v, finished %v", sent, notices.finished)
	}
	for _, m := range sent {
		if m.to == "member@example.test" || !strings.Contains(m.body, "$5.12 spent of $5.00") || !strings.Contains(m.body, "2 of its agents' calls") ||
			!strings.Contains(m.body, "agent_mission=m1") {
			t.Fatalf("email: %+v", m)
		}
	}
	if len(channels.msgs) != 1 || notices.marked != 1 || channels.msgs[0].DashboardURL != "https://x/cli-auth?agent_mission=m1" {
		t.Fatalf("channels: %+v marked %d", channels.msgs, notices.marked)
	}
}

type fakeTeams struct {
	due      []agentstore.MissionTeamNotice
	finished map[string]string
	marked   int
}

func (f *fakeTeams) ClaimMissionTeamNotices(context.Context, int, time.Duration, time.Time) ([]agentstore.MissionTeamNotice, error) {
	out := f.due
	f.due = nil
	return out, nil
}

func (f *fakeTeams) MarkMissionTeamNoticeChannels(context.Context, agentstore.MissionTeamNotice, time.Time) error {
	f.marked++
	return nil
}

func (f *fakeTeams) FinishMissionTeamNotice(_ context.Context, n agentstore.MissionTeamNotice, st, _ string, _ time.Time) error {
	f.finished[n.Reason] = st
	return nil
}

func (f *fakeTeams) RetryMissionTeamNotice(context.Context, agentstore.MissionTeamNotice, string, time.Time, int) error {
	return nil
}

// adr: 20261229103500 §6 — the message names the task and leaves out what an
// agent wrote.
func TestMissionTeamNotices(t *testing.T) {
	verified := time.Unix(1_800_000_000, 0)
	people := &fakePeople{accounts: map[string]state.Account{"owner": {ID: "owner", Email: "owner@example.test", EmailVerifiedAt: &verified}},
		members: []state.OrgMembership{{AccountID: "owner", Role: state.OrgRoleOwner}}, channels: []state.NotificationChannel{{ID: "c1"}}}
	notice := agentstore.MissionTeamNotice{MissionID: "m1", AccountID: "acct", OrgID: "org", Title: "Release 2", Team: "notes", TaskTitle: "agent text",
		ReviewURL: "https://x/?agent_mission=m1", Task: 3, Waiting: true}
	teams := &fakeTeams{finished: map[string]string{}}
	for i, reason := range []string{agentstore.TeamNoticeQuestion, agentstore.TeamNoticeStopped, agentstore.TeamNoticeStuck, agentstore.TeamNoticeWaiting} {
		n := notice
		n.Reason, n.Seq = reason, int64(i)
		teams.due = append(teams.due, n)
	}
	gone := notice
	gone.Reason, gone.Waiting = "gone", false
	teams.due = append(teams.due, gone)
	mail, channels := &fakeMailer{}, &missionChannels{}
	n := &agentapprovalnotify.MissionNotifier{Notices: &fakeNotices{finished: map[string]string{}}, Teams: teams, People: people, Mail: mail, Channels: channels}
	if err := n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := mail.take()
	if len(sent) != 4 || len(channels.msgs) != 4 || teams.marked != 4 || teams.finished["gone"] != agentstore.MissionNoticeSkipped || teams.finished[agentstore.TeamNoticeStuck] != agentstore.MissionNoticeSent {
		t.Fatalf("sent %d, channels %d, finished %v", len(sent), len(channels.msgs), teams.finished)
	}
	for i, want := range []string{"asked a question", "cannot start", "failed or was cancelled", "has not taken it"} {
		if b := sent[i].body; !strings.Contains(b, want) || !strings.Contains(b, `Task #3 of the mission "Release 2"`) || !strings.Contains(b, notice.ReviewURL) || strings.Contains(b, "agent text") {
			t.Fatalf("message %d: %s", i, b)
		}
	}
}
