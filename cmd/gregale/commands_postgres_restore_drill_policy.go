package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
	"golang.org/x/sync/errgroup"
)

const maxRestoreDrillPolicyDatabases = 32

type restoreDrillPolicy struct {
	SchemaVersion int                        `json:"schema_version"`
	Scope         *restoreDrillPolicyScope   `json:"scope,omitempty"`
	Databases     []restoreDrillPolicyTarget `json:"databases"`
}

type restoreDrillPolicyTarget struct {
	DatabaseID          string `json:"database_id"`
	VerificationReceipt string `json:"verification_receipt"`
	MaxAge              string `json:"max_age"`
	age                 time.Duration
}

type restoreDrillPolicyReport struct {
	SchemaVersion int                         `json:"schema_version"`
	Organization  string                      `json:"organization,omitempty"`
	Status        string                      `json:"status"`
	Code          string                      `json:"code"`
	Passed        bool                        `json:"passed"`
	Databases     []restoreDrillPolicyVerdict `json:"databases"`
}

type restoreDrillPolicyVerdict struct {
	DatabaseID               string   `json:"database_id"`
	Status                   string   `json:"status"`
	Code                     string   `json:"code"`
	Passed                   bool     `json:"passed"`
	MaxAgeSeconds            float64  `json:"max_age_seconds"`
	ExpectedScheduleRevision string   `json:"expected_schedule_revision,omitempty"`
	ObservedScheduleRevision *string  `json:"observed_schedule_revision,omitempty"`
	CheckAgeSeconds          *float64 `json:"check_age_seconds,omitempty"`
	LatestRunID              string   `json:"latest_run_id,omitempty"`
	FollowUpCommandArgs      []string `json:"follow_up_command_args,omitempty"`
	checkStartedAt           time.Time
}

func cmdPostgresRestoreDrillPolicy(path string) int {
	policy, err := readRestoreDrillPolicy(path)
	if err != nil {
		return printErr("Invalid restore drill policy", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	org := client.ProjectOrganization()
	if policy.Scope != nil {
		if err := checkRestoreDrillPolicyScope(context.Background(), client, policy); err != nil {
			return printErr("Could not confirm restore drill policy coverage", err)
		}
	}
	report := restoreDrillPolicyReport{
		SchemaVersion: 1, Organization: org, Status: "passed", Code: "restore_drill_policy_passed", Passed: true,
		Databases: make([]restoreDrillPolicyVerdict, len(policy.Databases)),
	}
	readRestoreDrillPolicyVerdicts(report.Databases, func(ctx context.Context, i int) restoreDrillPolicyVerdict {
		return evaluateRestoreDrillPolicyTarget(ctx, client, org, policy.Databases[i])
	})
	if !slices.ContainsFunc(report.Databases, func(verdict restoreDrillPolicyVerdict) bool { return !verdict.Passed }) {
		if policy.Scope != nil {
			if err := checkRestoreDrillPolicyScope(context.Background(), client, policy); err != nil {
				return printErr("Could not confirm restore drill policy coverage", err)
			}
		}
		if len(report.Databases) > 1 || policy.Scope != nil {
			// An unchanged revision and latest run across both rounds confirm
			// that the evidence agreed when the first round and any inventory
			// reread had finished.
			readRestoreDrillPolicyVerdicts(report.Databases, func(ctx context.Context, i int) restoreDrillPolicyVerdict {
				first := report.Databases[i]
				confirmed := readRestoreDrillPolicyEvidence(ctx, client, org, policy.Databases[i].age, first)
				if confirmed.Passed && confirmed.LatestRunID != first.LatestRunID {
					confirmed.Status, confirmed.Code, confirmed.Passed = "blocked", "restore_drill_policy_evidence_changed", false
				}
				return confirmed
			})
		}
	}
	decidedAt := time.Now()
	passedCount := 0
	for i := range report.Databases {
		verdict := &report.Databases[i]
		if !verdict.Passed {
			continue
		}
		if verdict.CheckAgeSeconds == nil || *verdict.CheckAgeSeconds < 0 {
			verdict.Status, verdict.Code, verdict.Passed = "unavailable", "restore_drill_evidence_unavailable", false
			continue
		}
		// The API evaluated evidence at some point after the request started.
		// Use that local bound to allow for network time without comparing clocks.
		age := *verdict.CheckAgeSeconds + decidedAt.Sub(verdict.checkStartedAt).Seconds()
		verdict.CheckAgeSeconds = &age
		if age > verdict.MaxAgeSeconds {
			verdict.Status, verdict.Code, verdict.Passed = "stale", "restore_drill_evidence_stale", false
			continue
		}
		verdict.FollowUpCommandArgs = nil
		passedCount++
	}
	if passedCount != len(report.Databases) {
		report.Status, report.Code, report.Passed = "blocked", "restore_drill_policy_blocked", false
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore drill policy %s (%d of %d databases passed)\n", report.Status, passedCount, len(report.Databases))
		for _, verdict := range report.Databases {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s (%s)\n", verdict.DatabaseID, verdict.Status, verdict.Code)
			if len(verdict.FollowUpCommandArgs) > 0 {
				_, _ = fmt.Fprintf(osStdout, "    %s\n", devSetupShellCommand(verdict.FollowUpCommandArgs))
			}
		}
	}
	if !report.Passed {
		return 1
	}
	return 0
}

// Each database gets its own deadline. Results retain policy order.
func readRestoreDrillPolicyVerdicts(verdicts []restoreDrillPolicyVerdict, read func(context.Context, int) restoreDrillPolicyVerdict) {
	var checks errgroup.Group
	checks.SetLimit(4)
	for i := range verdicts {
		checks.Go(func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			verdicts[i] = read(ctx, i)
			return nil
		})
	}
	_ = checks.Wait()
}

func readRestoreDrillPolicy(path string) (restoreDrillPolicy, error) {
	var policy restoreDrillPolicy
	raw, err := readHostingSetupFile(path, 64<<10)
	if err != nil {
		return policy, invalidRestoreDrillPolicy("Provide a readable regular policy JSON file with --policy.")
	}
	data, err := operations.CanonicalJSON([]byte(raw))
	if err != nil {
		return policy, invalidRestoreDrillPolicy("Provide one valid policy JSON object with unique keys.")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&policy) != nil || policy.SchemaVersion != 1 || len(policy.Databases) == 0 || len(policy.Databases) > maxRestoreDrillPolicyDatabases {
		return policy, invalidRestoreDrillPolicy("Provide schema_version 1 and between 1 and 32 databases.")
	}
	if policy.Scope != nil && !policy.Scope.valid() {
		return policy, invalidRestoreDrillPolicy("Use the scope from drill policy plan --pin-bindings.")
	}
	seen := make(map[string]bool, len(policy.Databases))
	for i := range policy.Databases {
		target := &policy.Databases[i]
		if !validPostgresRestoreDrillRunID(target.DatabaseID) || seen[target.DatabaseID] {
			return policy, invalidRestoreDrillPolicy(fmt.Sprintf("databases[%d] requires a unique canonical database UUID.", i))
		}
		seen[target.DatabaseID] = true
		if strings.TrimSpace(target.VerificationReceipt) == "" {
			return policy, invalidRestoreDrillPolicy(fmt.Sprintf("databases[%d] requires a verification_receipt file path.", i))
		}
		if !filepath.IsAbs(target.VerificationReceipt) {
			target.VerificationReceipt = filepath.Join(filepath.Dir(path), target.VerificationReceipt)
		}
		target.age, err = api.ParseManagedPostgresRestoreDrillMaxAge(target.MaxAge)
		if err != nil {
			return policy, invalidRestoreDrillPolicy(fmt.Sprintf("databases[%d] requires a positive max_age such as 24h or 7d.", i))
		}
	}
	return policy, nil
}

func evaluateRestoreDrillPolicyTarget(ctx context.Context, client *api.Client, org string, target restoreDrillPolicyTarget) restoreDrillPolicyVerdict {
	result := restoreDrillPolicyVerdict{DatabaseID: target.DatabaseID, MaxAgeSeconds: target.age.Seconds()}
	followUp := []string{"gregale"}
	if org != "" {
		followUp = append(followUp, "--org", org)
	}
	result.FollowUpCommandArgs = append(followUp, "postgres", "recovery", "status", target.DatabaseID, "--json")
	receipt, err := readRestoreDrillPolicyReceipt(target, org)
	if err != nil {
		result.Status, result.Code = "error", restoreDrillPolicyErrorCode(err)
		return result
	}
	result.ExpectedScheduleRevision = receipt.ScheduleRevision
	return readRestoreDrillPolicyEvidence(ctx, client, org, target.age, result)
}

func readRestoreDrillPolicyEvidence(ctx context.Context, client *api.Client, org string, age time.Duration, result restoreDrillPolicyVerdict) restoreDrillPolicyVerdict {
	result.ObservedScheduleRevision, result.CheckAgeSeconds, result.LatestRunID = nil, nil, ""
	result.checkStartedAt = time.Now()
	verdict, err := checkPostgresRestoreDrillFreshness(ctx, client, org, result.DatabaseID, age, true, result.ExpectedScheduleRevision)
	if err != nil {
		result.Status, result.Code, result.Passed = "error", restoreDrillPolicyErrorCode(err), false
		return result
	}
	result.Status, result.Code, result.Passed = verdict.Status, verdict.Code, verdict.Passed
	result.ObservedScheduleRevision, result.CheckAgeSeconds = verdict.ObservedScheduleRevision, verdict.CheckAgeSeconds
	if verdict.LatestAttempt != nil {
		result.LatestRunID = verdict.LatestAttempt.RunID
		if checked := verdict.LatestAttempt.CheckedAt; result.Passed && result.CheckAgeSeconds == nil &&
			checked != nil && !checked.IsZero() && !checked.After(verdict.EvaluatedAt) {
			age := verdict.EvaluatedAt.Sub(*checked).Seconds()
			result.CheckAgeSeconds = &age
		}
	}
	return result
}

func readRestoreDrillPolicyReceipt(target restoreDrillPolicyTarget, org string) (restoreDrillVerifyReceipt, error) {
	receipt, err := readVerifiedRestoreDrillReceipt(target.VerificationReceipt)
	if err != nil {
		return receipt, err
	}
	if err := receipt.checkOrganization(org); err != nil {
		return receipt, err
	}
	_, err = receipt.checkDatabase(target.DatabaseID)
	return receipt, err
}

func restoreDrillPolicyErrorCode(err error) string {
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Code != "" {
		return apiErr.Problem.Code
	}
	if isTransportError(err) {
		return transportProblem(err).Code
	}
	return "restore_drill_policy_check_failed"
}

func invalidRestoreDrillPolicy(detail string) error {
	return &api.APIError{Problem: *api.NewProblem(http.StatusBadRequest, "restore_drill_policy_invalid", "Invalid restore drill policy", detail)}
}
