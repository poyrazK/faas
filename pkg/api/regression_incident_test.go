package api

import (
	"strings"
	"testing"
)

func TestRegressionRollbackPath(t *testing.T) {
	for _, test := range []struct {
		route, want string
	}{
		{"GET /catalog", "/catalog"},
		{"GET /", "/"},
		{"POST /catalog", ""},
		{"GET /catalog/:id", ""},
		{"GET /catalog/{id}", ""},
		{"GET /catalog/*", ""},
		{"GET /catalog?private=value", ""},
		{"GET /catalog%2Fproducts", ""},
		{"GET /catalog path", ""},
		{"GET //other.example/catalog", ""},
	} {
		t.Run(test.route, func(t *testing.T) {
			incident := RegressionIncident{Route: test.route}
			if got := incident.RollbackPath(); got != test.want {
				t.Fatalf("rollback path = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRegressionRollbackAttemptID(t *testing.T) {
	const (
		appID      = "0baf5ad5-78c9-4f15-b416-30810d12655e"
		incidentID = "regression-a4f1caf0-fef0-42d7-a17f-887797599811"
	)
	current, target := "95baa41a-4222-4b0b-8891-68e22557e643", "95783421-aceb-4da5-92f1-be4ae37ac915"
	request := RollbackRequest{TargetDeploymentID: &target, ExpectedCurrentDeploymentID: &current, Reason: "restore"}
	attempt := RegressionRollbackAttemptID(incidentID, appID, request)
	upper := "regression-" + strings.ToUpper(strings.TrimPrefix(incidentID, "regression-"))
	if !ValidDeploymentAttemptID(attempt) || RegressionRollbackAttemptID(upper, appID, request) != attempt {
		t.Fatal("rollback attempt must be stable across UUID spellings")
	}
	request.TargetDeploymentID, request.ExpectedCurrentDeploymentID = &current, &target
	if RegressionRollbackAttemptID(incidentID, appID, request) == attempt {
		t.Fatal("changing the release pair must change the attempt")
	}
}
