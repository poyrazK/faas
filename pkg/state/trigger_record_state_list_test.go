// adr: 20261231100000
package state_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestListTriggerRecordsInState(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	_, appID, _ := seedLiveDeploy(t, s, ctx, "-record-state")
	trigger, err := s.CreateTriggerIfUnderQuota(ctx, appID, string(api.TriggerKindQueue), "jobs", false,
		[]byte(`{"mode":"queue"}`), "queue", 1, 1000, 3, 6*1024*1024, api.BrokerPoisonStrategyCommit, api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range []struct{ item, state string }{
		{"oldest", "dead_letter"}, {"waiting", "pending"}, {"middle", "dead_letter"}, {"newest", "dead_letter"},
	} {
		id, err := s.InsertTriggerRecord(ctx, trigger.ID.String(), r.item, []byte(`{}`), []byte(`{}`), []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `update trigger_records set state=$2, received_at=now() + $3 * interval '1 second' where id=$1`, id, r.state, i); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.ListTriggerRecordsInState(ctx, trigger.ID.String(), "dead_letter", 2)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows {
		got = append(got, row.ItemIdentifier)
	}
	if !slices.Equal(got, []string{"newest", "middle"}) {
		t.Fatalf("records = %v, want the two newest dead letters", got)
	}
}
