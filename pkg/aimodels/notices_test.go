// adr: 20261223123851 amendment 1 — each level is emailed once per fill,
// new money starts over, a refund is not "used up", and a level reached
// while an email is out keeps its own.
package aimodels_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestBalanceNotices(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := t.Context()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := aimodels.New(pool)
	newAccount := func(plan api.Plan) string {
		a, err := state.NewPgStore(pool).CreateAccount(ctx, "notice-"+uuid.NewString()+"@example.com", plan)
		if err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() map[string]aimodels.BalanceNotice {
		t.Helper()
		due, err := s.ClaimBalanceNotices(ctx, 50, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]aimodels.BalanceNotice{}
		for _, n := range due {
			out[n.AccountID] = n
		}
		return out
	}
	finish := func(n aimodels.BalanceNotice) {
		t.Helper()
		if err := s.FinishBalanceNotice(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	id := newAccount(api.PlanPro)
	spend := func(credit int64) {
		exec(`UPDATE ai_model_wallets SET credit_millicents = credit_millicents - $2 WHERE account_id = $1`, id, credit)
	}
	want := func(step, level string) aimodels.BalanceNotice {
		t.Helper()
		n, ok := claim()[id]
		if level == "" && ok {
			t.Fatalf("%s: unexpected notice %+v", step, n)
		}
		if level != "" && n.Level != level {
			t.Fatalf("%s: notice %+v, want level %s", step, n, level)
		}
		return n
	}

	if err := s.Purchase(ctx, id, "polar", "o1", 100_000, 100); err != nil {
		t.Fatal(err)
	}
	want("new credit", "")
	spend(79_000)
	want("21% left", "")
	spend(1_000)
	low := want("20% left", aimodels.LevelLow)
	if low.AvailableMillicents != 20_000 || low.AllowanceMillicents != 0 || low.IntegrationID != "" {
		t.Fatalf("low notice = %+v", low)
	}
	want("claimed already", "")
	exec(`UPDATE ai_model_balance_notices SET mail_after = now() WHERE account_id = $1`, id)
	want("an unfinished claim comes back", aimodels.LevelLow)
	spend(19_500)
	out := want("under 1% left", aimodels.LevelOut)
	finish(low) // the low email finishes late: "out" is still owed
	exec(`UPDATE ai_model_balance_notices SET mail_after = now() WHERE account_id = $1 AND mail_after IS NOT NULL`, id)
	want("out survives low's finish", aimodels.LevelOut)
	finish(out)
	spend(500)
	want("nothing left, already told", "")

	// New credit starts over from its own size, even if it is spent between
	// two checks.
	if _, err := s.Grant(ctx, id, "g1", 10_000, "test"); err != nil {
		t.Fatal(err)
	}
	want("a smaller pack is full again", "")
	spend(8_500)
	finish(want("15% of the smaller pack", aimodels.LevelLow))
	if _, err := s.Grant(ctx, id, "g2", 5_000, "test"); err != nil {
		t.Fatal(err)
	}
	spend(5_200)
	finish(want("20% left of a top-up spent between checks", aimodels.LevelLow))
	if _, err := s.Grant(ctx, id, "g3", 7_000, "test"); err != nil {
		t.Fatal(err)
	}
	spend(8_300)
	gone := want("all of a top-up spent between checks", aimodels.LevelOut)
	exec(`UPDATE ai_model_balance_notices SET mail_after = now() WHERE account_id = $1`, id)
	exec(`UPDATE accounts SET status = 'suspended' WHERE id = $1`, id)
	want("suspended while an email waits", "")
	exec(`UPDATE accounts SET status = 'active' WHERE id = $1`, id)
	finish(want("active again", aimodels.LevelOut))

	// A retry says what the first try said, though more was spent since.
	if _, err := s.Grant(ctx, id, "g4", 10_000, "test"); err != nil {
		t.Fatal(err)
	}
	want("full", "")
	spend(8_000)
	first := want("20%", aimodels.LevelLow)
	spend(500)
	exec(`UPDATE ai_model_balance_notices SET mail_after = now() WHERE account_id = $1`, id)
	if again := want("retried", aimodels.LevelLow); again != first || first.AvailableMillicents != 2_000 || gone.AvailableMillicents != 0 {
		t.Fatalf("retry = %+v, first = %+v", again, first)
	}
	finish(first)

	// A refund empties the balance without the owner using it. Its entry can
	// carry a time before the last check, which it was not visible to.
	if known, err := s.Refund(ctx, "polar", "o1", "r1", 100); err != nil || !known {
		t.Fatal(known, err)
	}
	exec(`UPDATE ai_model_credit_entries SET created_at = now() - interval '1 hour' WHERE account_id = $1 AND kind = 'refund'`, id)
	want("refunded", "")

	// Credit already gone at an account's first check.
	quick := newAccount(api.PlanScale)
	if err := s.Purchase(ctx, quick, "polar", "o2", 100_000, 100); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE ai_model_wallets SET credit_millicents = 0 WHERE account_id = $1`, quick)
	if n := claim()[quick]; n.Level != aimodels.LevelOut {
		t.Fatalf("spent before the first check: %+v", n)
	}

	// The allowance renews every month, whatever the last month ended with.
	if err := s.SetAllowances(ctx, aimodels.Allowances{ProMillicents: 50_000}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE ai_model_wallets SET credit_millicents = 0, allowance_used_millicents = 50_000 WHERE account_id = $1`, id)
	exec(`UPDATE ai_model_balance_notices SET allowance_month = allowance_month - interval '1 month', available_millicents = 0,
	             level = 'out', mail_after = NULL WHERE account_id = $1`, id)
	n := want("this month's allowance used up", aimodels.LevelOut)
	if n.AllowanceMillicents != 50_000 || n.AvailableMillicents != 0 {
		t.Fatalf("allowance notice = %+v", n)
	}
	finish(n)
	want("told this month", "")

	// Nobody is told on Free, while suspended, or without ever having money.
	for _, quiet := range []struct {
		plan   api.Plan
		status string
	}{{api.PlanFree, "active"}, {api.PlanScale, "suspended"}, {api.PlanHobby, "active"}} {
		other := newAccount(quiet.plan)
		exec(`INSERT INTO ai_model_wallets (account_id) VALUES ($1)`, other)
		exec(`UPDATE accounts SET status = $2 WHERE id = $1`, other, quiet.status)
		if n, ok := claim()[other]; ok {
			t.Errorf("%+v was told: %+v", quiet, n)
		}
	}
}

func TestOperatorSignals(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := t.Context()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := aimodels.New(pool)
	for name, on := range map[string]bool{"signal-on": true, "signal-off": false} {
		if err := s.PutSupplier(ctx, aimodels.SupplierUpdate{Name: name, Origin: "https://" + name + ".example", ResaleApproval: "contract",
			DailyCostLimitMillicents: 1000, Enabled: on, SealedKey: []byte("sealed")}); err != nil {
			t.Fatal(err)
		}
	}
	for _, day := range []string{"0", "1"} { // today and yesterday
		if _, err := pool.Exec(context.Background(), `INSERT INTO ai_model_supplier_days (supplier_id, usage_date, cost_millicents)
			SELECT id, (now() AT TIME ZONE 'UTC')::date - $1::int, 800 + $1::int FROM ai_model_suppliers WHERE name = 'signal-on'`, day); err != nil {
			t.Fatal(err)
		}
	}
	spend, err := s.SupplierSpendToday(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]aimodels.SupplierSpend{}
	for _, x := range spend {
		seen[x.Supplier] = x
	}
	if got := seen["signal-on"]; got.SpentMillicents != 800 || got.DailyCostLimitMillicents != 1000 {
		t.Errorf("spend today = %+v", got)
	}
	if _, ok := seen["signal-off"]; ok {
		t.Error("a supplier that is off is reported")
	}
	before, err := s.UnmatchedPurchases(ctx, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO events (actor, kind, at) VALUES ('apid', $1, now()), ('apid', $1, now() - interval '2 hours')`,
		aimodels.EventPurchaseUnmatched); err != nil {
		t.Fatal(err)
	}
	if after, err := s.UnmatchedPurchases(ctx, time.Hour); err != nil || after != before+1 {
		t.Errorf("unmatched = %d, %v; want %d", after, err, before+1)
	}
}
