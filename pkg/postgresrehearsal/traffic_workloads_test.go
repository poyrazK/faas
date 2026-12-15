package postgresrehearsal

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestNamedTrafficWorkloadValidation(t *testing.T) {
	const checkout = `{"name":"checkout","read_sql":"SELECT id FROM orders","write_sql":"UPDATE orders SET id=id"}`
	const inventory = `{"name":"inventory-sync","read_sql":"SELECT id FROM inventory","write_sql":"UPDATE inventory SET id=id","budget":{"max_write_extra_ms":8}}`
	workload, err := ParseTrafficWorkload([]byte(`{"coverage":"all_flagged","workloads":[` + checkout + "," + inventory + `]}`))
	if err != nil || len(workload.Workloads) != 2 {
		t.Fatalf("named workloads did not parse: %+v (%v)", workload, err)
	}
	plans := PlanNamedTraffic(&workload, []string{"001.sql"}, ".", nil, false)
	if PlanTraffic(&workload, []string{"001.sql"}, ".", nil, false) != nil || len(plans) != 2 ||
		plans[1].Name != "inventory-sync" || plans[1].Plan.Budget.MaxWriteExtraMS == nil || *plans[1].Plan.Budget.MaxWriteExtraMS != 8 {
		t.Fatalf("named work reused legacy policy or lost case limits: %+v", plans)
	}
	for _, input := range []string{
		`{"workloads":[]}`,
		`{"workloads":[` + checkout + "," + checkout + `]}`,
		`{"workloads":[` + checkout + "," + inventory + "," + checkout + `]}`,
		`{"read_sql":"SELECT 1","workloads":[` + checkout + `]}`,
		`{"workloads":[{"name":"Inventory","read_sql":"SELECT 1","write_sql":"UPDATE orders SET id=id"}]}`,
		`{"workloads":[{"name":"checkout","read_sql":"SELECT 1","write_sql":"DROP TABLE orders"}]}`,
	} {
		if _, err := ParseTrafficWorkload([]byte(input)); err == nil {
			t.Errorf("accepted invalid named policy %s", input)
		}
	}
}

func TestEvaluateNamedTrafficRetainsFailureAlongsideMissingCase(t *testing.T) {
	pass := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficBudgetPassed)
	fail := api.DescribePostgresMigrationTrafficBudget(api.PostgresMigrationTrafficLockTimeout)
	fail.Path, fail.Operation = "migrations/042.sql", "write"
	workloads := []api.PostgresMigrationTrafficWorkload{
		TrafficWorkloadResult("checkout", nil, nil, nil),
		TrafficWorkloadResult("inventory-sync", nil, nil, &fail),
	}
	got := EvaluateNamedTraffic(workloads)
	if got.Code != fail.Code || got.Workload != "inventory-sync" || got.Operation != "write" || got.Path != fail.Path {
		t.Fatalf("named violation masked by missing evidence: %+v", got)
	}
	workloads[1] = TrafficWorkloadResult("inventory-sync", nil, nil, &pass)
	got = EvaluateNamedTraffic(workloads)
	if got.Status != "insufficient_evidence" || got.Workload != "checkout" ||
		HasNamedTrafficEvidence(&api.PostgresMigrationTrafficSetup{Workloads: []string{"checkout", "inventory-sync"}}, workloads) {
		t.Fatalf("missing case passed the gate: %+v", got)
	}
}
