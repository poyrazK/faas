package envapproval_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envapproval"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestActsDirectly(t *testing.T) {
	tests := []struct {
		name  string
		actor envapproval.Actor
		want  bool
	}{
		{"personal account", envapproval.Actor{Personal: true}, true},
		{"personal account key", envapproval.Actor{Personal: true, Key: true}, true},
		{"owner", envapproval.Actor{Role: state.OrgRoleOwner}, true},
		{"admin", envapproval.Actor{Role: state.OrgRoleAdmin}, true},
		{"developer", envapproval.Actor{Role: state.OrgRoleDeveloper}, false},
		{"viewer", envapproval.Actor{Role: state.OrgRoleViewer}, false},
		{"no role", envapproval.Actor{}, false},
		{"admin key without the scope", envapproval.Actor{Role: state.OrgRoleAdmin, Key: true, KeyRole: state.OrgRoleAdmin}, false},
		{"admin key with the scope", envapproval.Actor{Role: state.OrgRoleAdmin, Key: true, KeyRole: state.OrgRoleAdmin, KeyDirect: true}, true},
		{"legacy key with the scope", envapproval.Actor{Role: state.OrgRoleAdmin, Key: true, KeyDirect: true}, false},
		{"developer key with the scope", envapproval.Actor{Role: state.OrgRoleDeveloper, Key: true, KeyRole: state.OrgRoleDeveloper, KeyDirect: true}, false},
		{"owner's CLI login key", envapproval.Actor{Role: state.OrgRoleOwner, Key: true, HolderKey: true}, true},
		{"developer's CLI login key", envapproval.Actor{Role: state.OrgRoleDeveloper, Key: true, HolderKey: true}, false},
		{"key whose creator lost the role", envapproval.Actor{Role: state.OrgRoleDeveloper, Key: true, KeyRole: state.OrgRoleAdmin, KeyDirect: true}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := envapproval.ActsDirectly(tc.actor); got != tc.want {
				t.Fatalf("ActsDirectly = %v, want %v", got, tc.want)
			}
			if envapproval.Hold(false, tc.actor) {
				t.Fatal("an unprotected environment held a change")
			}
			if got := envapproval.Hold(true, tc.actor); got == tc.want {
				t.Fatalf("Hold(protected) = %v, want %v", got, !tc.want)
			}
		})
	}
}

func TestTrafficProblem(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	pending := state.EnvironmentChange{ID: "c1", State: state.EnvironmentChangePending, ExpiresAt: now.Add(time.Hour)}
	expired := pending
	expired.ExpiresAt = now.Add(-time.Minute)
	approved := pending
	approved.State = state.EnvironmentChangeApproved
	rejected := pending
	rejected.State = state.EnvironmentChangeRejected
	superseded := pending
	superseded.State = state.EnvironmentChangeSuperseded
	tests := []struct {
		name     string
		live     state.EnvironmentChange
		ok       bool
		wantNil  bool
		wantHint string
	}{
		{"approved", approved, true, true, ""},
		{"pending", pending, true, false, "approve shop production c1"},
		{"rejected", rejected, true, false, "Deploy it again"},
		{"superseded", superseded, true, false, "Deploy it again"},
		{"expired", expired, true, false, "Deploy it again"},
		{"none", state.EnvironmentChange{}, false, false, "Deploy it again"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := envapproval.TrafficProblem(tc.live, tc.ok, "web@3", "shop", "production", now)
			if (p == nil) != tc.wantNil {
				t.Fatalf("problem = %+v, want nil %v", p, tc.wantNil)
			}
			if p != nil && (p.Code != api.CodeEnvironmentChangeHeld || !strings.Contains(p.Hint, tc.wantHint)) {
				t.Fatalf("problem = %+v, want code %s and hint %q", p, api.CodeEnvironmentChangeHeld, tc.wantHint)
			}
		})
	}
}

func TestDecisionProblem(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	c := state.EnvironmentChange{ID: "c1", State: state.EnvironmentChangePending, RequestedByAccountID: "dev",
		ExpiresAt: now.Add(time.Hour)}
	expired := c
	expired.ExpiresAt = now
	rejected := c
	rejected.State = state.EnvironmentChangeRejected
	admin := envapproval.Decider{AccountID: "admin"}
	tests := []struct {
		name    string
		change  state.EnvironmentChange
		decider envapproval.Decider
		approve bool
		comment string
		code    string
	}{
		{"approve", c, admin, true, "", ""},
		{"reject with reason", c, admin, false, "not this week", ""},
		{"reject without reason", c, admin, false, "  ", api.CodeValidation},
		{"comment too long", c, admin, true, strings.Repeat("x", api.ProtectedChangeCommentMax+1), api.CodeValidation},
		{"organization key", c, envapproval.Decider{AccountID: "admin", OrgKey: true}, true, "", api.CodeEnvironmentChangeSessionRequired},
		{"self", c, envapproval.Decider{AccountID: "dev"}, true, "", api.CodeEnvironmentChangeSelfApproval},
		{"expired", expired, admin, true, "", api.CodeEnvironmentChangeNotPending},
		{"decided", rejected, admin, true, "", api.CodeEnvironmentChangeNotPending},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := envapproval.DecisionProblem(tc.change, tc.decider, tc.approve, tc.comment, now)
			got := ""
			if p != nil {
				got = p.Code
			}
			if got != tc.code {
				t.Fatalf("code = %q, want %q (%+v)", got, tc.code, p)
			}
		})
	}
}

func TestView(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	c := state.EnvironmentChange{ID: "c1", Kind: state.EnvironmentChangeDeploy, State: state.EnvironmentChangePending,
		DeploymentID: "d1", RequestedByPrincipal: "dev@example.com", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	v := envapproval.View(c, envapproval.Names{Project: "shop", Environment: "production", App: "web", BaseURL: "https://gregale.dev/"}, now)
	if v.URL != "https://gregale.dev/dashboard/changes/c1" || v.ApproveCommand != "gregale environment change approve shop production c1" ||
		v.State != api.EnvironmentChangePending || v.Project != "shop" || v.App != "web" {
		t.Fatalf("view = %+v", v)
	}
	v = envapproval.View(c, envapproval.Names{}, now.Add(2*time.Hour))
	if v.State != api.EnvironmentChangeExpired || v.ApproveCommand != "" || v.URL != "" {
		t.Fatalf("expired view = %+v", v)
	}
}

// An approved rollback lets someone who does not act directly roll back only
// while the release it replaces still serves, within the approval window.
func TestApprovedRollbackApplies(t *testing.T) {
	now := time.Now()
	decided := now.Add(-time.Hour)
	approved := state.EnvironmentChange{Kind: state.EnvironmentChangeRollback, State: state.EnvironmentChangeApproved, DecidedAt: &decided,
		Summary: envapproval.EncodeRollbackSummary(envapproval.RollbackSummary{Release: "api", FromDeployment: "cur", To: "v1"})}
	pending := approved
	pending.State, pending.DecidedAt = state.EnvironmentChangePending, nil
	deploy := approved
	deploy.Kind = state.EnvironmentChangeDeploy
	used := approved
	used.AppliedAt = &now
	for _, tc := range []struct {
		name    string
		c       state.EnvironmentChange
		current string
		ttl     time.Duration
		want    bool
	}{
		{"approved, release it replaces serves", approved, "cur", 72 * time.Hour, true},
		{"another release serves", approved, "other", 72 * time.Hour, false},
		{"approval window over", approved, "cur", 30 * time.Minute, false},
		{"pending", pending, "cur", 72 * time.Hour, false},
		{"a deploy change", deploy, "cur", 72 * time.Hour, false},
		{"already used", used, "cur", 72 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := envapproval.ApprovedRollbackApplies(tc.c, tc.current, tc.ttl, now); got != tc.want {
				t.Fatalf("applies = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRollbackOutcomeMail(t *testing.T) {
	v := api.EnvironmentChange{Kind: "rollback", App: "api", Environment: "production", Project: "shop", RollbackTo: "dep-1"}
	subject, body, ok := envapproval.OutcomeMail(v, state.ReleaseApprovalEventEnvironmentChangeApproved, "admin", "")
	if !ok || !strings.Contains(subject, "Rollback approved") || !strings.Contains(body, "gregale rollback api --to dep-1") ||
		!strings.Contains(body, "asked for this rollback") {
		t.Fatalf("approved mail = %q %q", subject, body)
	}
	if _, body, _ := envapproval.OutcomeMail(v, state.ReleaseApprovalEventEnvironmentChangeRejected, "admin", "no"); !strings.Contains(body, "current release keeps serving") {
		t.Fatalf("rejected mail = %q", body)
	}
	if n := envapproval.Notice(v, state.ReleaseApprovalEventEnvironmentChangeRequested, "", ""); n.DeploymentID != "dep-1" {
		t.Fatalf("notice release = %q, want the rollback target", n.DeploymentID)
	}
}
