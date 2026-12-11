// adr: 20261017102231 — general admission follows the hot switch, the kinds
// list and the operations flag of the active account that owns the app.
package generaladmission_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/operations/generaladmission"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// countingStore counts app reads and can fail them.
type countingStore struct {
	mem   *state.MemStore
	reads atomic.Int32
	fail  atomic.Bool
}

func (c *countingStore) AppByID(ctx context.Context, id string) (state.App, error) {
	c.reads.Add(1)
	if c.fail.Load() {
		return state.App{}, errors.New("database unavailable")
	}
	return c.mem.AppByID(ctx, id)
}

func (c *countingStore) AccountByID(ctx context.Context, id string) (state.Account, error) {
	return c.mem.AccountByID(ctx, id)
}

func (c *countingStore) OrgByID(ctx context.Context, id string) (state.Org, error) {
	return c.mem.OrgByID(ctx, id)
}

func TestSourceDecide(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	account := func(email string, plan api.Plan) state.Account {
		a, err := mem.CreateAccount(ctx, email, plan)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	app := func(owner state.Account, slug string) state.App {
		a, err := mem.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	paid, free, suspended := account("paid@example.test", api.PlanPro), account("free@example.test", api.PlanFree), account("held@example.test", api.PlanPro)
	paidApp, freeApp, heldApp, goneApp := app(paid, "paid-app"), app(free, "free-app"), app(suspended, "held-app"), app(paid, "gone-app")
	if err := mem.UpdateAccountStatus(ctx, suspended.ID, state.AccountSuspended); err != nil {
		t.Fatal(err)
	}
	if err := mem.DeleteApp(ctx, goneApp.ID); err != nil {
		t.Fatal(err)
	}
	on := func() bool { return true }
	// A plan rule on the operations flag: Hobby, Pro and Scale only.
	var seen platformflags.Subject
	paidPlans := func(capability string, subject platformflags.Subject) bool {
		seen = subject
		return capability == generaladmission.Capability && subject.Plan != string(api.PlanFree)
	}
	noJobs := func() []string { return []string{operations.ExecutionHTTP, operations.ExecutionWorkflow} }

	tests := []struct {
		name   string
		source generaladmission.Source
		app    string
		open   bool
		kinds  []string
		reason string
	}{
		{"paid owner", generaladmission.Source{Switch: on, Store: mem, Enabled: paidPlans}, paidApp.ID, true, operations.ExecutionKinds(), ""},
		{"kinds narrowed", generaladmission.Source{Switch: on, Kinds: noJobs, Store: mem, Enabled: paidPlans}, paidApp.ID, true, noJobs(), ""},
		{"free owner", generaladmission.Source{Switch: on, Store: mem, Enabled: paidPlans}, freeApp.ID, false, nil, generaladmission.ReasonFlagOff},
		{"suspended owner", generaladmission.Source{Switch: on, Store: mem, Enabled: paidPlans}, heldApp.ID, false, nil, generaladmission.ReasonOwnerClosed},
		{"deleted app", generaladmission.Source{Switch: on, Store: mem, Enabled: paidPlans}, goneApp.ID, false, nil, generaladmission.ReasonOwnerClosed},
		{"unknown app", generaladmission.Source{Switch: on, Store: mem, Enabled: paidPlans}, "00000000-0000-0000-0000-000000000000", false, nil, generaladmission.ReasonUnavailable},
		{"no store", generaladmission.Source{Switch: on, Enabled: paidPlans}, paidApp.ID, false, nil, generaladmission.ReasonUnavailable},
		{"switch off", generaladmission.Source{Switch: func() bool { return false }, Store: mem, Enabled: paidPlans}, paidApp.ID, false, nil, ""},
		{"no switch", generaladmission.Source{Store: mem, Enabled: paidPlans}, paidApp.ID, false, nil, ""},
		{"no flag catalog", generaladmission.Source{Switch: on, Store: mem}, freeApp.ID, true, operations.ExecutionKinds(), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The caller's account does not decide: an organization member
			// who did not create the app is admitted like its creator.
			got := generaladmission.New(tt.source).Decide("member-account", tt.app)
			if got.Open != tt.open || got.Reason != tt.reason || (tt.open && !slices.Equal(got.Kinds, tt.kinds)) {
				t.Fatalf("Decide = %+v, want open=%v kinds=%v reason=%q", got, tt.open, tt.kinds, tt.reason)
			}
		})
	}
	seen = platformflags.Subject{}
	generaladmission.New(generaladmission.Source{Switch: on, Store: mem, Enabled: paidPlans}).Decide(paid.ID, paidApp.ID)
	if seen.AccountID != paid.ID || seen.Plan != string(api.PlanPro) {
		t.Fatalf("decided subject %+v, want the owning account with its plan", seen)
	}
}

// The owner read is reused for a short while; a failed read is not, and
// closes admission until a read succeeds.
func TestSourceOwnerCache(t *testing.T) {
	ctx := context.Background()
	mem := state.NewMemStore()
	owner, err := mem.CreateAccount(ctx, "owner@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "cached-app"})
	if err != nil {
		t.Fatal(err)
	}
	store := &countingStore{mem: mem}
	now := time.Now()
	clock := func() time.Time { return now }
	source := generaladmission.New(generaladmission.Source{Switch: func() bool { return true }, Store: store, Now: clock})

	store.fail.Store(true)
	if got := source.Decide(owner.ID, app.ID); got.Open || got.Reason != generaladmission.ReasonUnavailable {
		t.Fatalf("failed read = %+v, want closed and unavailable", got)
	}
	store.fail.Store(false)
	for range 3 {
		if got := source.Decide(owner.ID, app.ID); !got.Open {
			t.Fatalf("Decide = %+v, want open", got)
		}
	}
	if reads := store.reads.Load(); reads != 2 {
		t.Fatalf("app reads = %d, want 2 (one failed, one cached)", reads)
	}
	now = now.Add(time.Minute)
	source.Decide(owner.ID, app.ID)
	if reads := store.reads.Load(); reads != 3 {
		t.Fatalf("app reads after expiry = %d, want 3", reads)
	}
}

func TestKindsSetting(t *testing.T) {
	if err := generaladmission.ValidateKindsSetting(json.RawMessage(`"` + generaladmission.DefaultKinds + `"`)); err != nil {
		t.Fatalf("default rejected: %v", err)
	}
	for _, bad := range []string{`"http,cron"`, `"http,http"`, `true`, `["http"]`} {
		if generaladmission.ValidateKindsSetting(json.RawMessage(bad)) == nil {
			t.Fatalf("%s accepted", bad)
		}
		if kinds := generaladmission.KindsFromSetting(json.RawMessage(bad)); len(kinds) != 0 {
			t.Fatalf("%s opened %v; a bad value must open nothing", bad, kinds)
		}
	}
	if kinds := generaladmission.KindsFromSetting(json.RawMessage(`"job"`)); !slices.Equal(kinds, []string{"job"}) {
		t.Fatalf("job = %v", kinds)
	}
}
