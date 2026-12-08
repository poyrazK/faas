// adr: 20261205144951
package secretrotation_test

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestWeekStart(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-07T00:00:00Z":      "2026-12-07", // Monday
		"2026-12-06T23:59:59Z":      "2026-11-30", // Sunday
		"2026-12-09T12:00:00Z":      "2026-12-07",
		"2026-12-07T01:00:00+03:00": "2026-11-30", // still Sunday in UTC
	} {
		at, err := time.Parse(time.RFC3339, in)
		if err != nil {
			t.Fatal(err)
		}
		if got := secretrotation.WeekStart(at).Format(time.DateOnly); got != want {
			t.Errorf("WeekStart(%s) = %s, want %s", in, got, want)
		}
	}
}

type digestSent struct {
	recipient string
	notice    secretrotation.DigestNotice
}

// The sweep mails a personal account its own digest and an organization's
// digest to each of its owners, once a week, and nothing to an owner with
// nothing due or while the flag is off.
func TestDigestPass(t *testing.T) {
	ctx, s := t.Context(), state.NewMemStore()
	newAccount := func(email string) state.Account {
		t.Helper()
		a, err := s.CreateAccount(ctx, email, api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	personal, quiet := newAccount("personal@example.test"), newAccount("quiet@example.test")
	owner1, owner2, member := newAccount("owner1@example.test"), newAccount("owner2@example.test"), newAccount("member@example.test")
	org, err := s.CreateOrg(ctx, state.Org{Slug: "acme", Name: "Acme", Plan: api.PlanPro, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		id   string
		role state.OrgRole
	}{{owner1.ID, state.OrgRoleOwner}, {owner2.ID, state.OrgRoleAdmin}, {member.ID, state.OrgRoleAdmin}} {
		if err := s.AddOrgMember(ctx, org.ID, m.id, m.role, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpdateOrgMemberRole(ctx, org.ID, owner2.ID, state.OrgRoleOwner); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []struct {
		id    string
		every int
	}{{personal.ID, 10}, {org.ID, 10}, {quiet.ID, 365}} {
		group, err := s.CreateSecretGroup(ctx, state.SecretGroup{AccountID: owner.id, Name: "stripe-live", CreatedBy: owner.id}, 5)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetSecretGroupValue(ctx, group.Name, state.SecretGroupValue{AccountID: owner.id, Key: "WEBHOOK_SECRET",
			Ciphertext: []byte("sealed"), Kid: "kid", ValueHash: "h"}, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetSecretRotationPolicy(ctx, state.SecretRotationPolicy{AccountID: owner.id, TargetKind: state.SecretRotationTargetDefault, EveryDays: owner.every}, 10); err != nil {
			t.Fatal(err)
		}
	}

	enabled, now := false, time.Now().UTC().Add(20*24*time.Hour)
	var sent []digestSent
	d := &secretrotation.Digest{Store: s, Enabled: func() bool { return enabled }, Now: func() time.Time { return now },
		Notify: func(_ context.Context, recipient string, notice secretrotation.DigestNotice) error {
			sent = append(sent, digestSent{recipient, notice})
			return nil
		}}
	if err := d.Pass(ctx); err != nil || len(sent) != 0 {
		t.Fatalf("disabled pass sent %v, %v", sent, err)
	}
	enabled = true
	if err := d.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	got := summarizeSent(sent, map[string]string{personal.ID: "personal", owner1.ID: "owner1", owner2.ID: "owner2", org.ID: "acme"})
	if want := "owner1<-acme[acme] 1 overdue; owner2<-acme[acme] 1 overdue; personal<-personal[] 1 overdue"; got != want {
		t.Fatalf("first pass = %s\nwant %s", got, want)
	}
	for _, m := range sent {
		if !m.notice.WeekStart.Equal(secretrotation.WeekStart(now)) || m.notice.Digest.Items[0].Key != "WEBHOOK_SECRET" || !m.notice.Digest.Items[0].Overdue {
			t.Fatalf("notice %+v", m.notice)
		}
	}
	sent = nil
	if err := d.Pass(ctx); err != nil || len(sent) != 0 {
		t.Fatalf("second pass in the week sent %v, %v", sent, err)
	}
	now = now.Add(7 * 24 * time.Hour)
	if err := d.Pass(ctx); err != nil || len(sent) != 3 {
		t.Fatalf("next week sent %d, %v; want 3", len(sent), err)
	}
}

func summarizeSent(sent []digestSent, names map[string]string) string {
	out := make([]string, 0, len(sent))
	for _, m := range sent {
		out = append(out, names[m.recipient]+"<-"+names[m.notice.OwnerAccountID]+"["+m.notice.Digest.Org+"] "+
			strconv.Itoa(m.notice.Digest.Overdue)+" overdue")
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// BuildDigest names overdue keys first and caps the list, but counts all.
func TestBuildDigest(t *testing.T) {
	var items []api.SecretRotationItem
	for i := range api.SecretRotationDigestItemsMax + 5 {
		items = append(items, api.SecretRotationItem{Kind: api.SecretRotationKindGroup, SecretRotationTarget: api.SecretRotationTarget{Group: "g", Key: "SOON_" + string(rune('A'+i%26))},
			Status: api.SecretRotationStatusDueSoon, DueAt: "2026-12-09T10:00:00Z"})
	}
	items = append(items,
		api.SecretRotationItem{Kind: api.SecretRotationKindApp, SecretRotationTarget: api.SecretRotationTarget{App: "api", Scope: "default", Key: "LATE"},
			Status: api.SecretRotationStatusOverdue, OverdueDays: 3, DueAt: "2026-12-01T10:00:00Z"},
		api.SecretRotationItem{Kind: api.SecretRotationKindApp, SecretRotationTarget: api.SecretRotationTarget{App: "api", Scope: "default", Key: "FINE"},
			Status: api.SecretRotationStatusOK, DueAt: "2027-01-01T10:00:00Z"})
	d, ok := secretrotation.BuildDigest(items)
	if !ok || d.Overdue != 1 || d.DueSoon != api.SecretRotationDigestItemsMax+5 || len(d.Items) != api.SecretRotationDigestItemsMax {
		t.Fatalf("digest = %+v", d)
	}
	if first := d.Items[0]; first.Key != "LATE" || first.Target != "api" || first.Where != "default" || first.DueDate != "2026-12-01" || first.OverdueDays != 3 {
		t.Fatalf("first item = %+v", first)
	}
	if _, ok := secretrotation.BuildDigest(items[len(items)-1:]); ok {
		t.Fatal("a digest with nothing due")
	}
}
