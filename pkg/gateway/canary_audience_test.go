// adr: 20261224150000
package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/state"
)

// audienceBackend answers the flag caches' plan and cohort lookups.
type audienceBackend struct {
	*fakeBackend
	plan, cohorts string
	lookups       int
}

func (b *audienceBackend) FlagTenantPlanHeader(context.Context, string) string {
	b.lookups++
	return b.plan
}

func (b *audienceBackend) FlagEdgeCohortsHeader(context.Context, string, string, string) string {
	b.lookups++
	return b.cohorts
}

func TestCanaryAudienceSelection(t *testing.T) {
	const serving, candidate = "serving", "candidate"
	weights := []DeploymentWeightsRow{{ID: serving, TrafficPercent: 100}}
	byCustomer := canary.Audience{Customers: []string{"acme"}}
	for _, tc := range []struct {
		name, customer, plan, cohorts, versionKey string
		audience                                  canary.Audience
		weights                                   []DeploymentWeightsRow
		async                                     bool
		wantReason                                string
		wantLookups                               int
	}{
		{name: "a chosen customer", customer: "acme", audience: byCustomer, weights: weights, wantReason: "audience"},
		{name: "another customer", customer: "other", audience: byCustomer, weights: weights, wantReason: "weighted"},
		{name: "no verified customer", audience: byCustomer, weights: weights, wantReason: "weighted"},
		{name: "a chosen customer with a version key", customer: "acme", versionKey: "k", audience: byCustomer, weights: weights, wantReason: "audience"},
		{name: "a customer on the plan", customer: "other", plan: "pro", audience: canary.Audience{Plans: []string{"pro"}}, weights: weights, wantReason: "audience", wantLookups: 1},
		{name: "a customer on another plan", customer: "other", plan: "basic", audience: canary.Audience{Plans: []string{"pro"}}, weights: weights, wantReason: "weighted", wantLookups: 1},
		{name: "an unreadable plan", customer: "other", audience: canary.Audience{Plans: []string{"pro"}}, weights: weights, wantReason: "weighted", wantLookups: 1},
		{name: "a customer in the cohort", customer: "other", cohorts: "beta,vip", audience: canary.Audience{Cohorts: []string{"vip"}}, weights: weights, wantReason: "audience", wantLookups: 1},
		{name: "a customer in no cohort", customer: "other", cohorts: "none", audience: canary.Audience{Cohorts: []string{"none"}}, weights: weights, wantReason: "weighted", wantLookups: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, fixture, _ := newTestHandler(t)
			backend := &audienceBackend{fakeBackend: fixture, plan: tc.plan, cohorts: tc.cohorts}
			h.backend = backend
			r := httptest.NewRequest(http.MethodGet, "http://app.example/", nil)
			r = r.WithContext(withAuthenticated(r.Context(), Authenticated{PlatformTenantID: tc.customer}))
			snapshot := PublicRoutingSnapshot{Weights: tc.weights,
				Audiences: []state.CanaryAudienceTarget{{DeploymentID: candidate, Audience: tc.audience}}}
			h.selectPublicRoutingDeployment(r, fixture.app, PublicRoutingInputs{VersionKey: tc.versionKey}, &snapshot)
			want := serving
			if tc.wantReason == "audience" {
				want = candidate
			}
			if snapshot.SelectedDeploymentID != want || snapshot.SelectionReason != tc.wantReason {
				t.Fatalf("selected %s by %s, want %s by %s", snapshot.SelectedDeploymentID, snapshot.SelectionReason, want, tc.wantReason)
			}
			if backend.lookups != tc.wantLookups {
				t.Fatalf("flag cache lookups = %d, want %d", backend.lookups, tc.wantLookups)
			}
		})
	}
}

// Pins, async routes and an empty roster keep their own answers.
func TestCanaryAudienceDoesNotReplacePinsOrRefusals(t *testing.T) {
	h, fixture, _ := newTestHandler(t)
	r := httptest.NewRequest(http.MethodGet, "http://app.example/", nil)
	r = r.WithContext(withAuthenticated(r.Context(), Authenticated{PlatformTenantID: "acme"}))
	audiences := []state.CanaryAudienceTarget{{DeploymentID: "candidate", Audience: canary.Audience{Customers: []string{"acme"}}}}
	weights := []DeploymentWeightsRow{{ID: "serving", TrafficPercent: 100}}
	for name, tc := range map[string]struct {
		inputs   PublicRoutingInputs
		snapshot PublicRoutingSnapshot
	}{
		"async":        {PublicRoutingInputs{Async: true}, PublicRoutingSnapshot{Weights: weights, Async: true}},
		"empty roster": {PublicRoutingInputs{}, PublicRoutingSnapshot{}},
	} {
		snapshot := tc.snapshot
		snapshot.Audiences = audiences
		h.selectPublicRoutingDeployment(r, fixture.app, tc.inputs, &snapshot)
		if snapshot.SelectedDeploymentID == "candidate" {
			t.Errorf("%s: the audience selected the candidate", name)
		}
	}
}
