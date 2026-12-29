package state_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

var outreachNow = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

type outreachFixture struct {
	t       *testing.T
	ctx     context.Context
	s       *state.PgStore
	pool    *pgxpool.Pool
	account string
	other   string
	app     string
}

func newOutreachFixture(t *testing.T) *outreachFixture {
	t.Helper()
	s, pool, ctx := pgStoreAccountCreditsWithPool(t)
	f := &outreachFixture{t: t, ctx: ctx, s: s, pool: pool}
	for i, email := range []string{"outreach@example.com", "outreach-other@example.com"} {
		acct, err := s.CreateAccount(ctx, email, api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			f.account = acct.ID
		} else {
			f.other = acct.ID
		}
	}
	f.app = f.authApp("outreach-auth")
	return f
}

func (f *outreachFixture) authApp(slug string) string {
	f.t.Helper()
	var id string
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO apps (account_id, slug, ram_mb, max_concurrency, idle_timeout_s)
		VALUES ($1, $2, 256, 1, 60) RETURNING id::text`, f.account, slug).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	if _, _, err := f.s.LinkAuthCustomers(f.ctx, f.account, id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *outreachFixture) tenant(ref string) string {
	f.t.Helper()
	tenant, _, err := f.s.CreatePlatformTenant(f.ctx, f.account, ref, "Customer "+ref, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return tenant.ID
}

func (f *outreachFixture) mode(mode string, at time.Time, triggers ...string) {
	f.t.Helper()
	for _, trigger := range triggers {
		if err := f.s.SaveCustomerOutreachSetting(f.ctx, f.account, state.CustomerOutreachSetting{Trigger: trigger, Mode: mode}, at); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *outreachFixture) create(tenant, trigger string, at time.Time) (state.CustomerOutreachMessage, state.CustomerOutreachBlock) {
	f.t.Helper()
	m, block, err := f.s.CreateCustomerOutreach(f.ctx, state.CustomerOutreachDraftMessage{AccountID: f.account, TenantID: tenant,
		Trigger: trigger, ExpiresAt: at.Add(api.CustomerOutreachDraftTTL)}, at)
	if err != nil {
		f.t.Fatal(err)
	}
	return m, block
}

func (f *outreachFixture) mustCreate(tenant, trigger string, at time.Time) state.CustomerOutreachMessage {
	f.t.Helper()
	m, block := f.create(tenant, trigger, at)
	if block != "" {
		f.t.Fatalf("create %s at %s blocked: %s", trigger, at, block)
	}
	return m
}

func (f *outreachFixture) wantBlock(tenant, trigger string, at time.Time, want state.CustomerOutreachBlock) {
	f.t.Helper()
	if _, block := f.create(tenant, trigger, at); block != want {
		f.t.Fatalf("create %s at %s: block %q, want %q", trigger, at, block, want)
	}
}

func (f *outreachFixture) claim(at time.Time) state.CustomerOutreachClaim {
	f.t.Helper()
	c, err := f.s.ClaimCustomerOutreach(f.ctx, f.account, at)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *outreachFixture) nothingDue(at time.Time) {
	f.t.Helper()
	if c, err := f.s.ClaimCustomerOutreach(f.ctx, f.account, at); !errors.Is(err, state.ErrNotFound) {
		f.t.Fatalf("claim = %+v, %v; want ErrNotFound", c, err)
	}
}

func (f *outreachFixture) finish(c state.CustomerOutreachClaim, r state.CustomerOutreachResult, at time.Time) {
	f.t.Helper()
	if err := f.s.FinishCustomerOutreach(f.ctx, c.ID, c.LeaseID, r, at); err != nil {
		f.t.Fatal(err)
	}
}

func (f *outreachFixture) wantStatus(id, status, reason string) state.CustomerOutreachMessage {
	f.t.Helper()
	m, err := f.s.CustomerOutreachMessage(f.ctx, f.account, id)
	if err != nil {
		f.t.Fatal(err)
	}
	if m.Status != status || m.Reason != reason {
		f.t.Fatalf("message = %s %q, want %s %q", m.Status, m.Reason, status, reason)
	}
	return m
}

const outreachDay = 24 * time.Hour

var outreachSent = state.CustomerOutreachResult{Status: state.CustomerOutreachStatusSent}

// adr: 20261224150000 — a trigger starts off, a draft waits for the owner,
// an automatic one is queued, and turning a trigger off cancels what waits.
func TestCustomerOutreachModesPG(t *testing.T) {
	f := newOutreachFixture(t)
	settings, err := f.s.CustomerOutreachSettings(f.ctx, f.account)
	if err != nil || len(settings) != len(state.CustomerOutreachTriggers) {
		t.Fatalf("settings = %+v, %v", settings, err)
	}
	for i, s := range settings {
		if s.Trigger != state.CustomerOutreachTriggers[i] || s.Mode != state.CustomerOutreachOff {
			t.Errorf("setting %d = %+v, want %s off", i, s, state.CustomerOutreachTriggers[i])
		}
	}
	a, b := f.tenant("a"), f.tenant("b")
	f.wantBlock(a, state.CustomerOutreachUpgrade, outreachNow, state.CustomerOutreachBlockOff)

	f.mode(state.CustomerOutreachDraft, outreachNow, state.CustomerOutreachUpgrade)
	draft := f.mustCreate(a, state.CustomerOutreachUpgrade, outreachNow)
	if draft.Status != state.CustomerOutreachStatusDraft {
		t.Fatalf("status = %s, want draft", draft.Status)
	}
	f.nothingDue(outreachNow)
	if _, err := f.s.ApproveCustomerOutreach(f.ctx, f.other, draft.ID, outreachNow); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("another account's approval = %v, want ErrNotFound", err)
	}
	if m, err := f.s.ApproveCustomerOutreach(f.ctx, f.account, draft.ID, outreachNow); err != nil || m.Status != state.CustomerOutreachStatusQueued {
		t.Fatalf("approve = %+v, %v", m, err)
	}
	if _, err := f.s.DismissCustomerOutreach(f.ctx, f.account, draft.ID, outreachNow); !errors.Is(err, state.ErrConflict) {
		t.Errorf("dismiss after approval = %v, want ErrConflict", err)
	}

	f.mode(state.CustomerOutreachAuto, outreachNow, state.CustomerOutreachUpgrade)
	if m := f.mustCreate(b, state.CustomerOutreachUpgrade, outreachNow); m.Status != state.CustomerOutreachStatusQueued {
		t.Fatalf("automatic status = %s, want queued", m.Status)
	}
	f.mode(state.CustomerOutreachOff, outreachNow, state.CustomerOutreachUpgrade)
	f.wantStatus(draft.ID, state.CustomerOutreachStatusCanceled, state.CustomerOutreachReasonTriggerOff)
	f.nothingDue(outreachNow)

	for name, s := range map[string]state.CustomerOutreachSetting{
		"trigger": {Trigger: "birthday", Mode: state.CustomerOutreachDraft},
		"mode":    {Trigger: state.CustomerOutreachUpgrade, Mode: "sometimes"},
		"title":   {Trigger: state.CustomerOutreachUpgrade, Mode: state.CustomerOutreachDraft, Title: strings.Repeat("é", api.CustomerOutreachMaxTitleChars+1)},
		"body":    {Trigger: state.CustomerOutreachUpgrade, Mode: state.CustomerOutreachDraft, Body: strings.Repeat("x", api.CustomerOutreachMaxBodyBytes+1)},
	} {
		if err := f.s.SaveCustomerOutreachSetting(f.ctx, f.account, s, outreachNow); !errors.Is(err, state.ErrInvalidArgument) {
			t.Errorf("bad %s = %v, want ErrInvalidArgument", name, err)
		}
	}
	longest := state.CustomerOutreachSetting{Trigger: state.CustomerOutreachUpgrade, Mode: state.CustomerOutreachDraft,
		Title: strings.Repeat("é", api.CustomerOutreachMaxTitleChars), Body: strings.Repeat("x", api.CustomerOutreachMaxBodyBytes)}
	if err := f.s.SaveCustomerOutreachSetting(f.ctx, f.account, longest, outreachNow); err != nil {
		t.Errorf("longest text = %v", err)
	}
}

// adr: 20261224150000 §4 — one email per customer in 7 days and per trigger
// in 30; an ending trial ignores the 7 days but counts toward them.
func TestCustomerOutreachLimitsPG(t *testing.T) {
	f := newOutreachFixture(t)
	f.mode(state.CustomerOutreachAuto, outreachNow, state.CustomerOutreachTriggers...)
	tenant := f.tenant("limits")
	send := func(trigger string, at time.Time) {
		t.Helper()
		m := f.mustCreate(tenant, trigger, at)
		c := f.claim(at)
		if c.ID != m.ID {
			t.Fatalf("claimed %s, want %s", c.ID, m.ID)
		}
		f.finish(c, outreachSent, at)
	}
	send(state.CustomerOutreachUpgrade, outreachNow)
	f.wantBlock(tenant, state.CustomerOutreachHealthDrop, outreachNow.Add(6*outreachDay), state.CustomerOutreachBlockTooSoon)
	send(state.CustomerOutreachTrialEnding, outreachNow.Add(6*outreachDay))
	f.wantBlock(tenant, state.CustomerOutreachHealthDrop, outreachNow.Add(8*outreachDay), state.CustomerOutreachBlockTooSoon)
	send(state.CustomerOutreachHealthDrop, outreachNow.Add(14*outreachDay))
	f.wantBlock(tenant, state.CustomerOutreachUpgrade, outreachNow.Add(29*outreachDay), state.CustomerOutreachBlockTooSoon)
	f.wantBlock(tenant, state.CustomerOutreachTrialEnding, outreachNow.Add(35*outreachDay), state.CustomerOutreachBlockTooSoon)
	send(state.CustomerOutreachUpgrade, outreachNow.Add(31*outreachDay))
}

// adr: 20261224150000 §4 — a dismissed draft uses up its trigger only, an
// expired one nothing.
func TestCustomerOutreachDismissAndExpirePG(t *testing.T) {
	f := newOutreachFixture(t)
	f.mode(state.CustomerOutreachDraft, outreachNow, state.CustomerOutreachTriggers...)
	tenant := f.tenant("drafts")
	draft := f.mustCreate(tenant, state.CustomerOutreachUpgrade, outreachNow)
	f.wantBlock(tenant, state.CustomerOutreachUpgrade, outreachNow, state.CustomerOutreachBlockOpen)
	f.wantBlock(tenant, state.CustomerOutreachHealthDrop, outreachNow, state.CustomerOutreachBlockOpen)
	trial := f.mustCreate(tenant, state.CustomerOutreachTrialEnding, outreachNow)
	for _, id := range []string{draft.ID, trial.ID} {
		if _, err := f.s.DismissCustomerOutreach(f.ctx, f.account, id, outreachNow); err != nil {
			t.Fatal(err)
		}
	}
	f.wantBlock(tenant, state.CustomerOutreachUpgrade, outreachNow.Add(time.Hour), state.CustomerOutreachBlockTooSoon)
	health := f.mustCreate(tenant, state.CustomerOutreachHealthDrop, outreachNow.Add(time.Hour))

	late := health.ExpiresAt
	if _, err := f.s.ApproveCustomerOutreach(f.ctx, f.account, health.ID, late); !errors.Is(err, state.ErrConflict) {
		t.Errorf("approve an expired draft = %v, want ErrConflict", err)
	}
	again := f.mustCreate(tenant, state.CustomerOutreachHealthDrop, late)
	f.wantStatus(health.ID, state.CustomerOutreachStatusExpired, "")
	if n, err := f.s.ExpireCustomerOutreach(f.ctx, again.ExpiresAt); err != nil || n != 1 {
		t.Errorf("expired %d, %v; want 1", n, err)
	}
	if n, err := f.s.PruneCustomerOutreach(f.ctx, again.ExpiresAt); err != nil || n != 3 {
		t.Errorf("pruned %d, %v; want the 3 that finished earlier", n, err)
	}
}

// adr: 20261224150000 §4 — a late approval cannot get past the limits: they
// are checked again when a message is claimed.
func TestCustomerOutreachClaimChecksAgainPG(t *testing.T) {
	f := newOutreachFixture(t)
	f.mode(state.CustomerOutreachDraft, outreachNow, state.CustomerOutreachTriggers...)
	tenant := f.tenant("late")
	upgrade := f.mustCreate(tenant, state.CustomerOutreachUpgrade, outreachNow)
	trial := f.mustCreate(tenant, state.CustomerOutreachTrialEnding, outreachNow)
	for _, id := range []string{upgrade.ID, trial.ID} {
		if _, err := f.s.ApproveCustomerOutreach(f.ctx, f.account, id, outreachNow); err != nil {
			t.Fatal(err)
		}
	}
	accounts, err := f.s.CustomerOutreachDueAccounts(f.ctx, "", outreachNow, 10)
	if err != nil || !slices.Equal(accounts, []string{f.account}) {
		t.Fatalf("due accounts = %v, %v", accounts, err)
	}
	if after, err := f.s.CustomerOutreachDueAccounts(f.ctx, f.account, outreachNow, 10); err != nil || len(after) != 0 {
		t.Errorf("due accounts after the last = %v, %v", after, err)
	}
	c := f.claim(outreachNow)
	if c.ID != trial.ID {
		t.Fatalf("claimed %s first, want the ending trial", c.Trigger)
	}
	f.nothingDue(outreachNow)
	f.wantStatus(upgrade.ID, state.CustomerOutreachStatusCanceled, state.CustomerOutreachReasonTooSoon)
	f.finish(c, outreachSent, outreachNow)
}

// adr: 20261224150000 §7 — every attempt sends the same bytes, a lost answer
// counts as sent, a refusal does not, and attempts are bounded.
func TestCustomerOutreachSendPG(t *testing.T) {
	f := newOutreachFixture(t)
	f.mode(state.CustomerOutreachAuto, outreachNow, state.CustomerOutreachTriggers...)
	keyRefused := state.CustomerOutreachResult{Status: state.CustomerOutreachStatusFailed, Reason: state.CustomerOutreachReasonKeyRefused}
	refused := f.tenant("refused")
	f.mustCreate(refused, state.CustomerOutreachUpgrade, outreachNow)
	c := f.claim(outreachNow)
	f.finish(c, keyRefused, outreachNow)
	f.wantBlock(refused, state.CustomerOutreachUpgrade, outreachNow.Add(api.CustomerOutreachFailedPause-time.Second), state.CustomerOutreachBlockFailed)
	paused := outreachNow.Add(api.CustomerOutreachFailedPause)
	next := f.mustCreate(refused, state.CustomerOutreachUpgrade, paused)
	f.finish(f.claim(paused), outreachSent, paused)
	f.wantStatus(next.ID, state.CustomerOutreachStatusSent, "")

	// A new key ends the pause early.
	rekeyed := f.tenant("rekeyed")
	first := f.mustCreate(rekeyed, state.CustomerOutreachUpgrade, outreachNow)
	c = f.claim(outreachNow)
	stop := sha256.Sum256([]byte("rekeyed"))
	if err := f.s.SetCustomerOutreachPayload(f.ctx, first.ID, c.LeaseID, state.CustomerOutreachPayload{Sealed: []byte("sealed"),
		StopTokenSHA256: stop[:], AppID: f.app, OrgID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	f.finish(c, keyRefused, outreachNow)
	f.wantBlock(rekeyed, state.CustomerOutreachUpgrade, outreachNow.Add(time.Hour), state.CustomerOutreachBlockFailed)
	if err := f.s.SaveCustomerOutreachKey(f.ctx, f.account, f.app, []byte("new key"), outreachNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.mustCreate(rekeyed, state.CustomerOutreachUpgrade, outreachNow.Add(time.Hour))
	f.finish(f.claim(outreachNow.Add(time.Hour)), outreachSent, outreachNow.Add(time.Hour))

	lost := f.tenant("lost")
	m := f.mustCreate(lost, state.CustomerOutreachUpgrade, outreachNow)
	c = f.claim(outreachNow)
	token := sha256.Sum256([]byte("stop"))
	payload := state.CustomerOutreachPayload{Sealed: []byte("sealed"), StopTokenSHA256: token[:], AppID: f.app, OrgID: uuid.NewString()}
	if err := f.s.SetCustomerOutreachPayload(f.ctx, m.ID, uuid.NewString(), payload); !errors.Is(err, state.ErrConflict) {
		t.Errorf("payload under another lease = %v, want ErrConflict", err)
	}
	if err := f.s.SetCustomerOutreachPayload(f.ctx, m.ID, c.LeaseID, payload); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetCustomerOutreachPayload(f.ctx, m.ID, c.LeaseID, payload); !errors.Is(err, state.ErrConflict) {
		t.Errorf("second payload = %v, want ErrConflict: the bytes are fixed", err)
	}
	f.nothingDue(outreachNow)
	at := outreachNow.Add(api.CustomerOutreachLease)
	old := c
	for attempt := 2; attempt <= api.CustomerOutreachMaxAttempts; attempt++ {
		c = f.claim(at)
		if c.Attempts != attempt || string(c.PayloadSealed) != "sealed" || c.OrgID != payload.OrgID || c.ContactedAt == nil {
			t.Fatalf("attempt %d = %+v", attempt, c)
		}
		at = at.Add(api.CustomerOutreachLease)
	}
	if err := f.s.FinishCustomerOutreach(f.ctx, m.ID, old.LeaseID, outreachSent, at); !errors.Is(err, state.ErrConflict) {
		t.Errorf("finish under a lost lease = %v, want ErrConflict", err)
	}
	f.nothingDue(at)
	f.wantStatus(m.ID, state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonRetryExhausted)
	f.wantBlock(lost, state.CustomerOutreachHealthDrop, at, state.CustomerOutreachBlockTooSoon)
	var kept bool
	if err := f.pool.QueryRow(f.ctx, `SELECT payload_sealed IS NOT NULL FROM customer_outreach_messages WHERE id = $1`, m.ID).Scan(&kept); err != nil || kept {
		t.Errorf("payload kept after the end = %v, %v", kept, err)
	}

	retried := f.tenant("retried")
	m = f.mustCreate(retried, state.CustomerOutreachUpgrade, at)
	c = f.claim(at)
	if err := f.s.RetryCustomerOutreach(f.ctx, m.ID, c.LeaseID, at.Add(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	f.nothingDue(at)
	if m := f.wantStatus(m.ID, state.CustomerOutreachStatusQueued, ""); m.ContactedAt != nil {
		t.Errorf("a refused attempt counts as an email: %+v", m)
	}
}

// adr: 20261224150000 §5 — the stop link ends every trigger, keeps working
// after the message, and only the owner can undo it.
func TestCustomerOutreachStopPG(t *testing.T) {
	f := newOutreachFixture(t)
	f.mode(state.CustomerOutreachAuto, outreachNow, state.CustomerOutreachTriggers...)
	tenant := f.tenant("stop")
	m := f.mustCreate(tenant, state.CustomerOutreachUpgrade, outreachNow)
	c := f.claim(outreachNow)
	token, wrong := sha256.Sum256([]byte("token")), sha256.Sum256([]byte("wrong"))
	if err := f.s.SetCustomerOutreachPayload(f.ctx, m.ID, c.LeaseID, state.CustomerOutreachPayload{Sealed: []byte("x"),
		StopTokenSHA256: token[:], AppID: f.app, OrgID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	f.finish(c, outreachSent, outreachNow)
	trial := f.mustCreate(tenant, state.CustomerOutreachTrialEnding, outreachNow)

	stop, err := f.s.CustomerOutreachStop(f.ctx, token[:])
	if err != nil || stop.TenantID != tenant || stop.CustomerName != "Customer stop" || stop.OptedOut {
		t.Fatalf("stop link = %+v, %v", stop, err)
	}
	if _, err := f.s.StopCustomerOutreach(f.ctx, wrong[:], outreachNow); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("unknown link = %v, want ErrNotFound", err)
	}
	if err := f.s.SetCustomerOutreachOptOut(f.ctx, f.account, tenant, true, outreachNow); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if stop, err := f.s.StopCustomerOutreach(f.ctx, token[:], outreachNow); err != nil || !stop.OptedOut {
			t.Fatalf("stop = %+v, %v", stop, err)
		}
	}
	f.wantStatus(trial.ID, state.CustomerOutreachStatusCanceled, state.CustomerOutreachReasonOptedOut)
	f.wantBlock(tenant, state.CustomerOutreachTrialEnding, outreachNow, state.CustomerOutreachBlockOptedOut)
	outs, err := f.s.CustomerOutreachOptOuts(f.ctx, f.account, tenant)
	if err != nil || len(outs) != 1 || outs[0].Source != state.CustomerOutreachStopCustomer {
		t.Fatalf("opt-outs = %+v, %v; want the customer's own", outs, err)
	}
	if err := f.s.SetCustomerOutreachOptOut(f.ctx, f.other, tenant, false, outreachNow); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("another account's undo = %v, want ErrNotFound", err)
	}
	if err := f.s.SetCustomerOutreachOptOut(f.ctx, f.account, tenant, false, outreachNow); err != nil {
		t.Fatal(err)
	}
	f.mustCreate(tenant, state.CustomerOutreachTrialEnding, outreachNow)
}

// adr: 20261224150000 §2 — mail goes to the tenant's organization in a
// linked app, one with a key first.
func TestCustomerOutreachTargetsPG(t *testing.T) {
	f := newOutreachFixture(t)
	org := uuid.NewString()
	applied, err := f.s.ApplyAuthCustomerOrg(f.ctx, state.AuthCustomerOrgChange{AccountID: f.account, AppID: f.app, OrgID: org,
		Slug: "acme", TenantLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	f.tenant("unlinked")
	targets := func() map[string]state.CustomerOutreachTarget {
		t.Helper()
		got, err := f.s.CustomerOutreachTargets(f.ctx, f.account, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := targets()
	if len(got) != 1 {
		t.Fatalf("targets = %+v (applied %+v)", got, applied)
	}
	for _, target := range got {
		if target.AppID != f.app || target.OrgID != org || target.KeySealed != nil {
			t.Errorf("target without a key = %+v", target)
		}
	}
	if err := f.s.SaveCustomerOutreachKey(f.ctx, f.other, f.app, []byte("k"), outreachNow); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("key for another account's app = %v, want ErrNotFound", err)
	}
	if err := f.s.SaveCustomerOutreachKey(f.ctx, f.account, f.app, []byte("k1"), outreachNow); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SaveCustomerOutreachKey(f.ctx, f.account, f.app, []byte("k2"), outreachNow); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets() {
		if string(target.KeySealed) != "k2" {
			t.Errorf("target = %+v, want the replaced key", target)
		}
	}
	keys, err := f.s.CustomerOutreachKeys(f.ctx, f.account)
	if err != nil || len(keys) != 1 || keys[0].AppSlug != "outreach-auth" {
		t.Errorf("keys = %+v, %v", keys, err)
	}
	if removed, err := f.s.DeleteCustomerOutreachKey(f.ctx, f.account, f.app); err != nil || !removed {
		t.Errorf("delete key = %v, %v", removed, err)
	}
	if _, err := f.s.UnlinkAuthCustomers(f.ctx, f.account, f.app); err != nil {
		t.Fatal(err)
	}
	if got := targets(); len(got) != 0 {
		t.Errorf("targets of an unlinked app = %+v", got)
	}
}

// adr: 20261224150000 §4 — replicas creating, claiming, stopping and
// switching off at once neither deadlock nor send a customer two emails.
func TestCustomerOutreachConcurrentPG(t *testing.T) {
	f := newOutreachFixture(t)
	f.mode(state.CustomerOutreachAuto, outreachNow, state.CustomerOutreachTriggers...)
	tenants := make([]string, 4)
	for i := range tenants {
		tenants[i] = f.tenant(string(rune('a' + i)))
	}
	others := state.CustomerOutreachTriggers[1:]
	errs := make(chan error, 1000)
	var wg sync.WaitGroup
	for worker := range 4 {
		wg.Go(func() {
			for round := range 12 {
				at := outreachNow.Add(time.Duration(round) * time.Second)
				trigger := others[(worker+round)%len(others)]
				_, _, err := f.s.CreateCustomerOutreach(f.ctx, state.CustomerOutreachDraftMessage{AccountID: f.account,
					TenantID: tenants[(worker+round)%len(tenants)], Trigger: trigger, ExpiresAt: at.Add(time.Hour)}, at)
				errs <- err
				c, err := f.s.ClaimCustomerOutreach(f.ctx, f.account, at)
				if errors.Is(err, state.ErrNotFound) {
					continue
				}
				errs <- err
				if err == nil {
					errs <- f.s.FinishCustomerOutreach(f.ctx, c.ID, c.LeaseID, outreachSent, at)
				}
			}
		})
	}
	wg.Go(func() {
		for round := range 12 {
			mode := []string{state.CustomerOutreachOff, state.CustomerOutreachAuto}[round%2]
			errs <- f.s.SaveCustomerOutreachSetting(f.ctx, f.account, state.CustomerOutreachSetting{Trigger: others[0], Mode: mode}, outreachNow)
			errs <- f.s.SetCustomerOutreachOptOut(f.ctx, f.account, tenants[0], round%2 == 0, outreachNow)
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	var most, sent int
	if err := f.pool.QueryRow(f.ctx, `SELECT COALESCE(max(n), 0), COALESCE(sum(n), 0) FROM (SELECT count(*) AS n FROM customer_outreach_messages
		WHERE contacted_at IS NOT NULL GROUP BY tenant_id) per`).Scan(&most, &sent); err != nil {
		t.Fatal(err)
	}
	if most != 1 || sent < 3 {
		t.Errorf("most emails to one customer = %d of %d, want 1 each", most, sent)
	}
}
