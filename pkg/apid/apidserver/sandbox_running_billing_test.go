// adr: 20261214155209 amendment 1 (slice 2) — a session's charge draws on
// the month's allowance before overage, the usage pages show sandbox
// running time, and the live-date notice is mailed once per account while
// billing is in shadow.
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const sandboxBillingSessionID = "00000000-0000-4000-8000-0000000000b1"

// fakeSandboxBilling serves one account's sandbox month and records the
// notices sent.
type fakeSandboxBilling struct {
	month agentstore.SandboxRunningMonth
	due   []string

	mu       sync.Mutex
	recorded []string
}

func (f *fakeSandboxBilling) SandboxRunningMonth(context.Context, string, time.Time) (agentstore.SandboxRunningMonth, error) {
	return f.month, nil
}

func (f *fakeSandboxBilling) SandboxSessionsAmong(_ context.Context, _ string, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		if id == sandboxBillingSessionID {
			out[id] = true
		}
	}
	return out, nil
}

func (f *fakeSandboxBilling) DueSandboxRunningBillingNotices(context.Context, time.Time, int, int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, id := range f.due {
		if !strings.Contains(strings.Join(f.recorded, ","), id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func (f *fakeSandboxBilling) RecordSandboxRunningBillingNotice(_ context.Context, accountID string, liveDate time.Time, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, accountID+"@"+liveDate.Format(time.DateOnly))
	return true, nil
}

func gbHours(n int64) int64 { return n * api.SecondsPerGBHour }

func TestSandboxUsageCharge(t *testing.T) {
	e := entityAPISetup(t) // Pro: 1,000 included GB-hours
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Minute)
	if err := e.store.AppendUsage(ctx, e.acct.ID, "00000000-0000-4000-8000-0000000000a1", "00000000-0000-4000-8000-0000000000a2",
		now, gbHours(900), 0, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	overage := func(gbh int64) int64 { return gbh * api.OverageMillicentsPerGBHour }
	cases := []struct {
		name    string
		mode    string
		session int64
		want    api.SandboxUsageCharge
	}{
		{"off, within the allowance", "off", gbHours(50), api.SandboxUsageCharge{Basis: "included"}},
		{"off, past the allowance", "off", gbHours(150), api.SandboxUsageCharge{Basis: "overage", AmountMillicents: overage(50)}},
		{"shadow, past the allowance", "shadow", gbHours(150), api.SandboxUsageCharge{Basis: "overage", AmountMillicents: overage(50)}},
		{"no use", "shadow", 0, api.SandboxUsageCharge{Basis: "included"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.s.SetRuntimeValueForTest(t, apidserver.RuntimeConfigSandboxRunningBillingModeKey, json.RawMessage(`"`+tc.mode+`"`)) //nolint:contextcheck // the helper uses t.Context()
			got, err := e.s.SandboxUsageChargeForTest(ctx, e.acct, tc.session)
			tc.want.RateMillicentsPerGBHour = api.OverageMillicentsPerGBHour
			if err != nil || got != tc.want {
				t.Fatalf("charge = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	t.Run("live counts the session's rows once", func(t *testing.T) {
		// Live: the session's 150 GB-hours are already the month's rows.
		if err := e.store.AppendUsage(ctx, e.acct.ID, sandboxBillingSessionID, sandboxBillingSessionID, now, gbHours(150), 0, 0, 0, 0, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
		e.s.SetRuntimeValueForTest(t, apidserver.RuntimeConfigSandboxRunningBillingModeKey, json.RawMessage(`"live"`)) //nolint:contextcheck // the helper uses t.Context()
		got, err := e.s.SandboxUsageChargeForTest(ctx, e.acct, gbHours(150))
		want := api.SandboxUsageCharge{Basis: "overage", AmountMillicents: overage(50), RateMillicentsPerGBHour: api.OverageMillicentsPerGBHour, Billed: true}
		if err != nil || got != want {
			t.Fatalf("charge = %+v, %v; want %+v", got, err, want)
		}
	})
}

func TestSandboxUsagePages(t *testing.T) {
	e := entityAPISetup(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Minute)
	if err := e.store.AppendUsage(ctx, e.acct.ID, sandboxBillingSessionID, sandboxBillingSessionID, now, gbHours(2), 0, 0, 0, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxBilling{month: agentstore.SandboxRunningMonth{BilledMBSeconds: gbHours(2), Sessions: 1, ShadowMBSeconds: gbHours(3)}}
	e.s.SetSandboxBillingForTest(fake)
	e.s.SetRuntimeValueForTest(t, apidserver.RuntimeConfigSandboxRunningBillingModeKey, json.RawMessage(`"live"`))

	rec := e.do(t, http.MethodGet, "/v1/usage/summary", nil, nil)
	var summary api.UsageSummaryResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &summary) != nil {
		t.Fatalf("summary = %d %s", rec.Code, rec.Body.String())
	}
	want := api.SandboxUsageSummaryResponse{BillingMode: "live", Sessions: 1, GBHours: 2, ShadowGBHours: 3}
	if summary.Sandboxes == nil || *summary.Sandboxes != want {
		t.Fatalf("sandboxes = %+v, want %+v", summary.Sandboxes, want)
	}

	rec = e.do(t, http.MethodGet, "/v1/usage", nil, nil)
	var rows []api.UsageResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rows) != nil || len(rows) != 1 {
		t.Fatalf("usage = %d %s", rec.Code, rec.Body.String())
	}
	if rows[0].AppID != sandboxBillingSessionID || rows[0].Kind != api.UsageKindSandbox {
		t.Fatalf("row = %+v, want the session marked sandbox", rows[0])
	}

	// Nothing to show: the line is omitted.
	fake.month = agentstore.SandboxRunningMonth{}
	rec = e.do(t, http.MethodGet, "/v1/usage/summary", nil, nil)
	summary = api.UsageSummaryResponse{}
	if json.Unmarshal(rec.Body.Bytes(), &summary) != nil || summary.Sandboxes != nil {
		t.Fatalf("sandboxes = %+v, want omitted", summary.Sandboxes)
	}
}

func TestSandboxRunningBillingNotice(t *testing.T) {
	e := entityAPISetup(t)
	ctx := t.Context()
	mailer := &apidserver.RecordingMailer{}
	*e.s.Mailer() = mailer
	fake := &fakeSandboxBilling{due: []string{e.acct.ID}}
	e.s.SetSandboxBillingForTest(fake)
	set := func(key, value string) {
		t.Helper()
		e.s.SetRuntimeValueForTest(t, key, json.RawMessage(`"`+value+`"`))
		e.s.ResetSandboxNoticeClockForTest()
	}
	soon := time.Now().UTC().AddDate(0, 0, api.SandboxRunningBillingNoticeDays-1).Format(time.DateOnly)
	later := time.Now().UTC().AddDate(0, 0, api.SandboxRunningBillingNoticeDays+6).Format(time.DateOnly)

	steps := []struct {
		name, mode, date string
		mails            int
	}{
		{"off sends nothing", "off", later, 0},
		{"shadow without a date sends nothing", "shadow", "", 0},
		{"shadow under 14 days ahead sends nothing", "shadow", soon, 0},
		{"shadow 20 days ahead mails the account", "shadow", later, 1},
		{"once per account and date", "shadow", later, 1},
	}
	for _, st := range steps {
		set(apidserver.RuntimeConfigSandboxRunningBillingModeKey, st.mode)
		set(apidserver.RuntimeConfigSandboxRunningBillingLiveDateKey, st.date)
		e.s.MailSandboxRunningBillingNoticesForTest(ctx)
		if got := len(mailer.Snapshot()); got != st.mails {
			t.Fatalf("%s: %d emails, want %d", st.name, got, st.mails)
		}
	}
	msg := mailer.Snapshot()[0]
	live, _ := time.Parse(time.DateOnly, later)
	if !strings.Contains(msg.Subject, live.Format("January 2, 2006")) || !strings.Contains(msg.TextBody, "$0.05 per GB-hour") ||
		!strings.Contains(msg.TextBody, "1000 included GB-hours") {
		t.Fatalf("email = %q\n%s", msg.Subject, msg.TextBody)
	}
	if len(fake.recorded) != 1 || fake.recorded[0] != e.acct.ID+"@"+later {
		t.Fatalf("recorded = %v", fake.recorded)
	}
}

func TestSandboxRunningBillingLiveDateSetting(t *testing.T) {
	for _, tc := range []struct {
		value string
		ok    bool
	}{{`""`, true}, {`"2027-01-15"`, true}, {`"2027-1-15"`, false}, {`"soon"`, false}, {`15`, false}} {
		if err := apidserver.ValidateSandboxRunningBillingLiveDateForTest(json.RawMessage(tc.value)); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok %v", tc.value, err, tc.ok)
		}
	}
}
