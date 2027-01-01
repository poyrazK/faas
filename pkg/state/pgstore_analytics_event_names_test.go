//go:build !no_pg

// adr: 20261231200000
package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPg_RegisterAnalyticsNames(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, _, _ := seedLiveDeploy(t, s, ctx)
	project, err := s.CreateProject(ctx, state.Project{AccountID: acct, Slug: "event-names"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := s.ProjectEnvironmentBySlug(ctx, acct, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	register := func(events, properties []string) error {
		return s.RegisterAnalyticsNames(ctx, state.AnalyticsNameRegistration{Events: events, Properties: properties, MaxNames: 2, MaxPropertyKeys: 1,
			Scope: state.FeatureFlagScope{AccountID: acct, ProjectID: project.ID, EnvironmentID: env.ID}})
	}
	counts := func(names, keys int) {
		t.Helper()
		var gotNames, gotKeys int
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM flag_event_names WHERE environment_id = $1),
			(SELECT count(*) FROM analytics_property_keys WHERE environment_id = $1)`, env.ID).Scan(&gotNames, &gotKeys); err != nil {
			t.Fatal(err)
		}
		if gotNames != names || gotKeys != keys {
			t.Fatalf("registered %d names and %d keys; want %d and %d", gotNames, gotKeys, names, keys)
		}
	}
	if err := register([]string{"page_viewed"}, []string{"path"}); err != nil {
		t.Fatal(err)
	}
	counts(1, 1)
	// Known names are left alone; events or properties alone are enough.
	if err := register([]string{"page_viewed"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := register([]string{"page_viewed", "signup", "order"}, nil); !errors.Is(err, state.ErrAnalyticsEventNameLimit) {
		t.Fatalf("past the name limit: %v", err)
	}
	counts(1, 1)
	if err := register([]string{"signup"}, []string{"plan"}); !errors.Is(err, state.ErrAnalyticsPropertyKeyLimit) {
		t.Fatalf("past the key limit: %v", err)
	}
	counts(1, 1)
	if err := register([]string{"signup"}, []string{"path"}); err != nil {
		t.Fatal(err)
	}
	counts(2, 1)
}
