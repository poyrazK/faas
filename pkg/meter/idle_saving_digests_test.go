// adr: 20261107122928 — amendment 10: the weekly idle-savings email.
package meter_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/routeresources"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// digestMinutes serves resource minutes per app.
type digestMinutes struct {
	MemStore *state.MemStore
	rows     map[uuid.UUID][]routeresources.InstanceMinute
}

func (d *digestMinutes) InstanceResourceMinutes(_ context.Context, appID uuid.UUID, _, _ time.Time, _ int) ([]routeresources.InstanceMinute, bool, error) {
	return d.rows[appID], false, nil
}

// cpuAwakeHour is an hour a day awake on the app's own CPU at a 16 MB peak
// in a 1024 MB app, plus one minute from before the day.
func cpuAwakeHour(now time.Time) []routeresources.InstanceMinute {
	var rows []routeresources.InstanceMinute
	for i := 1; i <= 60; i++ {
		rows = append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-time.Duration(i) * time.Minute),
			Samples: 60, AwakeReason: api.AwakeReasonCPU, MemPeakMB: 16, MemLimitMB: 984})
	}
	return append(rows, routeresources.InstanceMinute{InstanceID: "i1", Minute: now.Add(-30 * time.Hour), Samples: 60, MemPeakMB: 16, MemLimitMB: 984})
}

type digestFixture struct {
	ctx     context.Context
	mem     *state.MemStore
	acct    state.Account
	mailer  *fakeMailer
	now     time.Time
	release bool
	loop    *meter.Loop
}

func newDigestFixture(t *testing.T) *digestFixture {
	t.Helper()
	f := &digestFixture{ctx: context.Background(), mem: state.NewMemStore(), mailer: &fakeMailer{},
		now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), release: true}
	f.acct = makeAccount(t, f.ctx, f.mem, api.PlanPro)
	minutes := &digestMinutes{MemStore: f.mem, rows: map[uuid.UUID][]routeresources.InstanceMinute{}}
	for _, slug := range []string{"busy", "quiet"} {
		app, err := f.mem.CreateApp(f.ctx, state.App{AccountID: f.acct.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 1024, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		if slug == "busy" {
			minutes.rows[uuid.MustParse(app.ID)] = cpuAwakeHour(f.now)
		}
	}
	f.loop = meter.NewLoop(statetest.NewMem(minutes), nil, nil, nil, nil, f.mailer, nil, nil, nil,
		func() time.Time { return f.now }, discardLog(), nil, nil).
		WithIdleSavingDigest("https://api.gregale.test", func(platformflags.Subject) bool { return f.release })
	return f
}

func (f *digestFixture) run(t *testing.T) error {
	t.Helper()
	return f.loop.RunIdleSavingDigestsOnce(f.ctx)
}

func TestIdleSavingDigestOncePerWeekUntilUnsubscribed(t *testing.T) {
	t.Parallel()
	f := newDigestFixture(t)
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	if f.mailer.count() != 1 {
		t.Fatalf("mails = %d, want 1", f.mailer.count())
	}
	msg := f.mailer.sent[0]
	if msg.To[0] != f.acct.Email || msg.Subject != "Your app busy could bill less" ||
		!strings.Contains(msg.TextBody, "- busy: about 7.1 GB-hours a week awake while idle. It uses CPU on its own") ||
		!strings.Contains(msg.TextBody, "- busy: about 5.2 GB-hours a week from RAM it does not use. Memory peaked at 16 MB of 1024 MB") ||
		strings.Contains(msg.TextBody, "quiet") {
		t.Fatalf("mail = %q\n%s", msg.Subject, msg.TextBody)
	}
	link := strings.Trim(msg.Headers["List-Unsubscribe"], "<>")
	u, err := url.Parse(link)
	if err != nil || u.Host != "api.gregale.test" || u.Path != meter.IdleSavingDigestUnsubscribePath || !strings.Contains(msg.TextBody, link) {
		t.Fatalf("unsubscribe link = %q", link)
	}

	// Later ticks of the same week send nothing.
	f.now = f.now.Add(26 * time.Hour)
	if err := f.run(t); err != nil || f.mailer.count() != 1 {
		t.Fatalf("same week: err=%v mails=%d, want 1", err, f.mailer.count())
	}
	// The link turns it off for the subject.
	subject, err := f.mem.OptOutIdleSavingDigestByToken(f.ctx, u.Query().Get("token"))
	if err != nil || subject != f.acct.ID {
		t.Fatalf("unsubscribe = %q, %v", subject, err)
	}
	f.now = f.now.AddDate(0, 0, 7)
	if err := f.run(t); err != nil || f.mailer.count() != 1 {
		t.Fatalf("after unsubscribe: err=%v mails=%d, want 1", err, f.mailer.count())
	}
}

func TestIdleSavingDigestRetriesAFailedSend(t *testing.T) {
	t.Parallel()
	f := newDigestFixture(t)
	f.mailer.sendErr = errors.New("smtp down")
	if err := f.run(t); err == nil {
		t.Fatal("failed send: want an error")
	}
	if done, _ := f.mem.IdleSavingDigestRecorded(f.ctx, f.acct.ID, f.now); done {
		t.Fatal("failed send: week recorded, want it forgotten for a retry")
	}
	f.mailer.sendErr = nil
	if err := f.run(t); err != nil || f.mailer.count() != 2 {
		t.Fatalf("retry: err=%v attempts=%d, want 2", err, f.mailer.count())
	}
}

func TestIdleSavingDigestSendsNothingWithoutASaving(t *testing.T) {
	t.Parallel()
	f := newDigestFixture(t)
	f.release = false
	if err := f.run(t); err != nil || f.mailer.count() != 0 {
		t.Fatalf("unreleased: err=%v mails=%d, want 0", err, f.mailer.count())
	}
	f.release = true
	// A week whose minutes no longer show the busy app saving enough.
	f.now = f.now.AddDate(0, 0, 14)
	if err := f.run(t); err != nil || f.mailer.count() != 0 {
		t.Fatalf("nothing to save: err=%v mails=%d, want 0", err, f.mailer.count())
	}
	if done, _ := f.mem.IdleSavingDigestRecorded(f.ctx, f.acct.ID, f.now); !done {
		t.Fatal("nothing to save: week not recorded, want it recorded so the week is not read again")
	}
}
