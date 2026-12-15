package state

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
)

func TestPlatformEventFamiliesMemory(t *testing.T) { platformEventFamiliesContract(t, NewMemStore()) }

// takePlatformEvents claims every due published event, keyed by type.
func takePlatformEvents(t *testing.T, s any) map[string][]eventcontract.Envelope {
	t.Helper()
	works := s.(PublishedEventWorkStore)
	out := map[string][]eventcontract.Envelope{}
	for {
		work, err := works.ClaimDuePublishedEvent(t.Context(), time.Now().Add(24*time.Hour))
		if errors.Is(err, ErrNotFound) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope eventcontract.Envelope
		if err = json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err = works.FinishPublishedEvent(t.Context(), work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		out[envelope.Type] = append(out[envelope.Type], envelope)
	}
}

func platformEventTypes(events map[string][]eventcontract.Envelope) string {
	var types []string
	for typ, list := range events {
		for range list {
			types = append(types, typ)
		}
	}
	sort.Strings(types)
	return strings.Join(types, ",")
}

// adr: 20261207230000 — Product Control, builds, park and custom domains
// publish platform events in the transaction of the change, kept only when
// received, with IDs and small facts only.
func platformEventFamiliesContract(t *testing.T, s productPlanTestStore) {
	t.Helper()
	ctx := t.Context()
	f := newProductPlanFixture(ctx, t, s)
	st := s.(Store)
	account, app, tenant := f.scope.AccountID, f.scope.AppID, f.scope.TenantID
	// The fixture created the customer before anything subscribed: kept nothing.
	if got := takePlatformEvents(t, s); len(got) != 0 {
		t.Fatalf("unreceived platform events kept: %s", platformEventTypes(got))
	}
	subs := s.(EventSubscriptionStore)
	for _, sub := range [][2]string{{api.ProductEventSource, "product.*"}, {api.BuildEventSource, "build.*"},
		{api.AppEventSource, "app.*"}, {api.DomainEventSource, "domain.*"}} {
		if _, _, err := subs.UpsertEventSubscription(ctx, account, app, sub[0], sub[1], json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}

	// Product Control: a plan change, a payment method and a suspension.
	if _, err := s.SetProductCustomer(ctx, account, app, api.ProductCustomer{TenantID: tenant, Plan: "pro", AuthOrganizationID: f.scope.OrganizationID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.(ProductTrialConversionStore).SetProductCustomerPaymentMethod(ctx, account, app, tenant, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProductCustomer(ctx, account, app, api.ProductCustomer{TenantID: tenant, Plan: "pro", Suspended: true, AuthOrganizationID: f.scope.OrganizationID}); err != nil {
		t.Fatal(err)
	}
	got := takePlatformEvents(t, s)
	if want := "product.customer.payment_method_saved,product.customer.plan_changed,product.customer.suspended"; platformEventTypes(got) != want {
		t.Fatalf("product events = %s, want %s", platformEventTypes(got), want)
	}
	changed := got[api.ProductEventCustomerPlanChanged][0]
	var plan struct{ AppID, TenantID, Plan, PreviousPlan string }
	if err := json.Unmarshal(changed.Data, &plan); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	_ = json.Unmarshal(changed.Data, &raw)
	if raw["app_id"] != app || raw["tenant_id"] != tenant || raw["plan"] != "pro" || raw["previous_plan"] != "starter" ||
		changed.Source != api.ProductEventSource || changed.AccountID != account || changed.Producer != eventcontract.AppProducer(app) {
		t.Fatalf("plan_changed = %+v data %s", changed, changed.Data)
	}

	// Builds: a build that succeeds.
	dep, err := s.CreateDeployment(ctx, Deployment{AppID: app, Kind: DeploymentKindTarball, Scope: "default", Status: DeployBuilding})
	if err != nil {
		t.Fatal(err)
	}
	build, err := st.CreateBuild(ctx, dep.ID, DeploymentKindTarball, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateBuildStatus(ctx, build.ID, BuildRunning, "", true, false); err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateBuildStatus(ctx, build.ID, BuildSucceeded, "", false, true); err != nil {
		t.Fatal(err)
	}
	got = takePlatformEvents(t, s)
	if platformEventTypes(got) != api.BuildEventSucceeded {
		t.Fatalf("build events = %s", platformEventTypes(got))
	}
	_ = json.Unmarshal(got[api.BuildEventSucceeded][0].Data, &raw)
	if raw["build_id"] != build.ID || raw["deployment_id"] != dep.ID || raw["app_id"] != app {
		t.Fatalf("build data = %s", got[api.BuildEventSucceeded][0].Data)
	}

	// Apps: a park that completes with no instance to drain.
	parks := s.(AppParkTransitionStore)
	transition, _, err := parks.BeginAppParkTransition(ctx, app, AppActive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parks.CompleteDrainedAppParkTransition(ctx, transition.ID); err != nil {
		t.Fatal(err)
	}
	got = takePlatformEvents(t, s)
	if platformEventTypes(got) != api.AppEventParked {
		t.Fatalf("park events = %s", platformEventTypes(got))
	}

	// Custom domains: verification and certificate issuance.
	domain := "events-" + strings.ToLower(app[:8]) + ".example.com"
	if _, err = st.CreateCustomDomain(ctx, domain, app, "token"); err != nil {
		t.Fatal(err)
	}
	if err = st.MarkDomainVerified(ctx, domain); err != nil {
		t.Fatal(err)
	}
	if err = st.UpdateCustomDomainCertStatus(ctx, domain, CustomDomainCertIssued, time.Now().Add(90*24*time.Hour), "", time.Now()); err != nil {
		t.Fatal(err)
	}
	got = takePlatformEvents(t, s)
	if want := "domain.certificate_issued,domain.verified"; platformEventTypes(got) != want {
		t.Fatalf("domain events = %s, want %s", platformEventTypes(got), want)
	}
	_ = json.Unmarshal(got[api.DomainEventVerified][0].Data, &raw)
	if raw["domain"] != domain || raw["app_id"] != app {
		t.Fatalf("domain data = %s", got[api.DomainEventVerified][0].Data)
	}
}
