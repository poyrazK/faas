package apidserver

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDashboardFixRetentionCardOrderAndLegacyUpdates(t *testing.T) {
	segment := 0
	fix := api.AnalyticsDashboardFixRetention{
		Review: "43776b39-b3de-4c7a-a609-1f427114b12d", Recovery: "c98cd541-e499-43cd-ac4c-c6b24d35a50b",
		Activation: "531d9857-7e6e-48dd-9cf3-a76e072515db", Segment: &segment, FollowUpDays: 7,
	}
	fixKey, err := dashboardCardKey(api.AnalyticsDashboardCard{FixRetention: &fix})
	if err != nil {
		t.Fatal(err)
	}
	existing := []string{"exports", fixKey, "pdf"}
	board := dashboardResponse(state.AnalyticsDashboard{ReportKeys: existing})
	if !slices.Equal(board.ReportKeys, []string{"exports", "pdf"}) || len(board.Cards) != 3 || board.Cards[1].FixRetention == nil {
		t.Fatalf("mixed cards = %+v", board)
	}
	legacy := api.AnalyticsDashboardUpdateRequest{ReportKeys: []string{"pdf", "exports"}}
	keys, err := dashboardKeysForUpdate(legacy, existing)
	if err != nil || !slices.Equal(keys, []string{"pdf", fixKey, "exports"}) {
		t.Fatalf("legacy reorder = %v, %v", keys, err)
	}
	next := []api.AnalyticsDashboardCard{board.Cards[1], board.Cards[2]}
	keys, err = dashboardKeysForUpdate(api.AnalyticsDashboardUpdateRequest{Cards: &next}, existing)
	if err != nil || !slices.Equal(keys, []string{fixKey, "pdf"}) {
		t.Fatalf("mixed reorder = %v, %v", keys, err)
	}
	other := fix
	other.Activation = strings.ToUpper(fix.Activation)
	duplicate := []api.AnalyticsDashboardCard{{FixRetention: &fix}, {FixRetention: &other}}
	if _, err := dashboardKeysForUpdate(api.AnalyticsDashboardUpdateRequest{Cards: &duplicate}, existing); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("duplicate comparison should be rejected: %v", err)
	}
	other.Segment = nil
	if _, err := dashboardCardKey(api.AnalyticsDashboardCard{FixRetention: &other}); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("missing segment should be rejected: %v", err)
	}
	if _, err := dashboardKeysForUpdate(api.AnalyticsDashboardUpdateRequest{ReportKeys: []string{fixKey}}, existing); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("raw storage reference should be rejected: %v", err)
	}
}
