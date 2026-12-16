package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
)

type restoreDrillPolicyVerification struct {
	SchemaVersion       int                                 `json:"schema_version"`
	Organization        string                              `json:"organization,omitempty"`
	Status              string                              `json:"status"`
	Code                string                              `json:"code"`
	Passed              bool                                `json:"passed"`
	MaxNewDrills        int                                 `json:"max_new_drills"`
	AdmissionsAttempted int                                 `json:"admissions_attempted"`
	Databases           []restoreDrillPolicyVerificationRow `json:"databases"`
}

type restoreDrillPolicyVerificationRow struct {
	DatabaseID       string  `json:"database_id"`
	ScheduleRevision string  `json:"schedule_revision,omitempty"`
	ReceiptPath      string  `json:"receipt_path"`
	MaxAgeSeconds    float64 `json:"max_age_seconds"`
	Status           string  `json:"status"`
	Code             string  `json:"code"`
	Passed           bool    `json:"passed"`
	RunOrigin        string  `json:"run_origin,omitempty"`
	RunID            string  `json:"run_id,omitempty"`
	RequestID        string  `json:"request_id,omitempty"`
	Resumable        bool    `json:"resumable,omitempty"`
}

type restoreDrillPolicyVerifyOptions struct {
	requestKey        string
	recover           bool
	dryRun            bool
	timeout, interval time.Duration
	onWait            func()
}

func cmdPostgresRestoreDrillPolicyVerify(args []string) int {
	fs := newFlagSet("postgres drill policy verify", flag.ContinueOnError)
	planPath := fs.String("plan", "", "reviewed restore drill policy plan JSON")
	policyPath := fs.String("policy", "", "reviewed restore drill policy JSON")
	maxNew := fs.Int("max-new-drills", maxRestoreDrillPolicyDatabases, "maximum number of drill admissions to attempt")
	concurrency := fs.Int("concurrency", 1, "maximum concurrent verifications, from 1 to 8")
	requestKey := fs.String("request-key", "", "lowercase SHA-256 key for stable admission identities")
	recover := fs.Bool("recover", false, "recover reviewed runs without submitting admissions")
	dryRun := fs.Bool("dry-run", false, "preview verification decisions and admission needs")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait deadline for each drill and cleanup")
	interval := fs.Duration("poll-interval", 2*time.Second, "time between run status reads")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *planPath == "" || *policyPath == "" || *maxNew < 0 || *timeout <= 0 || *interval <= 0 {
		return printErr("Invalid restore drill policy verification",
			invalidRestoreDrillPolicy("Supply --plan and --policy, a nonnegative admission limit, and positive wait durations."))
	}
	if *concurrency < 1 || *concurrency > maxRestoreDrillPolicyConcurrency {
		return printErr("Invalid restore drill policy concurrency", invalidRestoreDrillPolicy("--concurrency must be between 1 and 8."))
	}
	if flagSet(fs, "request-key") {
		decoded, err := hex.DecodeString(*requestKey)
		if err != nil || len(decoded) != sha256.Size || *requestKey != strings.ToLower(*requestKey) {
			return printErr("Invalid restore drill request key", invalidRestoreDrillPolicy("Supply a 64-character lowercase SHA-256 key."))
		}
	}
	if *recover {
		if *requestKey == "" || flagSet(fs, "max-new-drills") && *maxNew != 0 {
			return printErr("Invalid restore drill recovery", invalidRestoreDrillPolicy("--recover requires --request-key and an admission limit of zero."))
		}
		*maxNew = 0
	}
	policy, err := readRestoreDrillPolicy(*policyPath)
	if err != nil {
		return printErr("Invalid restore drill policy", err)
	}
	plan, err := readRestoreDrillVerificationPlan(*planPath, policy)
	if err != nil {
		return printErr("Invalid restore drill policy plan", err)
	}
	if err := resolveRestoreDrillBatchReceiptPaths(&policy, *planPath, *policyPath); err != nil {
		return printErr("Invalid restore drill policy receipt paths", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	org := client.ProjectOrganization()
	if org != plan.Organization {
		return printErr("Restore drill policy plan target mismatch",
			restoreDrillPolicyScopeError("restore_drill_policy_environment_changed", "Select the organization or personal context used to draft the plan."))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if policy.Scope != nil {
		if err := checkRestoreDrillPolicyScope(ctx, client, policy); err != nil {
			return printErr("Could not confirm restore drill policy coverage", err)
		}
	}
	options := restoreDrillPolicyVerifyOptions{requestKey: *requestKey, recover: *recover, dryRun: *dryRun, timeout: *timeout, interval: *interval}
	if *dryRun {
		return printRestoreDrillPolicyPreflight(preflightRestoreDrillPolicy(ctx, client, plan, policy, options, *maxNew))
	}
	report := restoreDrillPolicyVerification{
		SchemaVersion: 1, Organization: org, Status: "passed", Code: "restore_drill_policy_verified", Passed: true,
		MaxNewDrills: *maxNew, Databases: make([]restoreDrillPolicyVerificationRow, len(policy.Databases)),
	}
	report.AdmissionsAttempted = verifyRestoreDrillPolicyBatch(ctx, client, plan, policy, options, *concurrency, *maxNew, report.Databases)
	for _, result := range report.Databases {
		if !result.Passed {
			report.Status, report.Code, report.Passed = "blocked", "restore_drill_policy_verification_incomplete", false
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore drill policy verification %s (%d admission requests)\n", report.Status, report.AdmissionsAttempted)
		for _, row := range report.Databases {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s (%s)  %s\n", row.DatabaseID, row.Status, row.Code, row.ReceiptPath)
		}
	}
	if !report.Passed {
		return 1
	}
	return 0
}

func readRestoreDrillVerificationPlan(path string, policy restoreDrillPolicy) (restoreDrillPolicyPlan, error) {
	var plan restoreDrillPolicyPlan
	raw, err := readHostingSetupFile(path, 256<<10)
	if err != nil {
		return plan, invalidRestoreDrillPolicy("Use a readable regular JSON file saved by drill policy plan.")
	}
	data, err := operations.CanonicalJSON([]byte(raw))
	if err != nil || json.Unmarshal(data, &plan) != nil || plan.SchemaVersion != 1 || !plan.InventoryComplete ||
		plan.Policy == nil || plan.Policy.SchemaVersion != 1 || len(plan.Databases) != len(policy.Databases) {
		return plan, invalidRestoreDrillPolicy("Use a version 1 plan with complete inventory for the policy's database list.")
	}
	reviewedScope := plan.Policy.Scope
	if (reviewedScope == nil) != (policy.Scope == nil) || reviewedScope != nil &&
		(*reviewedScope != *policy.Scope || reviewedScope.Organization != plan.Organization ||
			reviewedScope.ProjectID != plan.ProjectID || reviewedScope.EnvironmentID != plan.EnvironmentID) {
		return plan, invalidRestoreDrillPolicy("Use the same destination scope and binding pin as the reviewed plan.")
	}
	rows := make(map[string]restoreDrillPolicyPlanResult, len(plan.Databases))
	for _, row := range plan.Databases {
		if _, exists := rows[row.DatabaseID]; exists || !validPostgresRestoreDrillRunID(row.DatabaseID) ||
			(row.Status != "ready" && row.Status != "blocked") ||
			(row.Status == "ready" && !validPostgresRestoreDrillRunID(row.ScheduleRevision)) {
			return plan, invalidRestoreDrillPolicy("The plan must have one reviewed schedule row per database.")
		}
		rows[row.DatabaseID] = row
	}
	for i, target := range policy.Databases {
		row, ok := rows[target.DatabaseID]
		if !ok {
			return plan, invalidRestoreDrillPolicy("The policy database list must match the reviewed plan.")
		}
		plan.Databases[i] = row
	}
	return plan, nil
}

func resolveRestoreDrillBatchReceiptPaths(policy *restoreDrillPolicy, inputs ...string) error {
	seen := make(map[string]bool, len(policy.Databases)+len(inputs))
	for _, input := range inputs {
		path, err := absoluteRestoreDrillReceiptPath(input)
		if err != nil {
			return err
		}
		seen[path] = true
	}
	for i := range policy.Databases {
		target := &policy.Databases[i]
		path, err := absoluteRestoreDrillReceiptPath(target.VerificationReceipt)
		if err != nil {
			return err
		}
		if seen[path] {
			return invalidRestoreDrillPolicy("Give each database a distinct receipt path outside the plan and policy files.")
		}
		seen[path] = true
		target.VerificationReceipt = path
	}
	for path := range seen {
		for parent := filepath.Dir(path); parent != path; parent = filepath.Dir(parent) {
			if seen[parent] {
				return invalidRestoreDrillPolicy("A receipt path conflicts with the directory needed for another receipt or input file.")
			}
			path = parent
		}
	}
	return nil
}

func absoluteRestoreDrillReceiptPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for parent := filepath.Dir(abs); ; parent = filepath.Dir(parent) {
		dir, err := filepath.EvalSymlinks(parent)
		if err == nil {
			suffix, err := filepath.Rel(parent, abs)
			if err != nil {
				return "", err
			}
			return filepath.Join(dir, suffix), nil
		}
		if !os.IsNotExist(err) || filepath.Dir(parent) == parent {
			return "", err
		}
	}
}

func verifyRestoreDrillPolicyTarget(ctx context.Context, client *api.Client, target restoreDrillPolicyTarget, row restoreDrillPolicyPlanResult, options restoreDrillPolicyVerifyOptions, batch *restoreDrillPolicyBatch) restoreDrillPolicyVerificationRow {
	receipt := runRestoreDrillPolicyTarget(ctx, client, target, row, options, batch)
	result := restoreDrillPolicyVerificationRow{
		DatabaseID: target.DatabaseID, ScheduleRevision: row.ScheduleRevision, ReceiptPath: target.VerificationReceipt,
		MaxAgeSeconds: target.age.Seconds(), Status: receipt.Status, Code: receipt.Code, Passed: receipt.Passed && !receipt.ReceiptWriteFailed,
		RunOrigin: receipt.RunOrigin, RunID: receipt.RunID, RequestID: receipt.RequestID,
		Resumable: len(receipt.ResumeCommandArgs) > 0 && !receipt.Passed && !receipt.ReceiptWriteFailed,
	}
	if receipt.ReceiptWriteFailed {
		result.Status, result.Code = "blocked", "restore_drill_verify_receipt_write_failed"
	}
	return result
}

func runRestoreDrillPolicyTarget(ctx context.Context, client *api.Client, target restoreDrillPolicyTarget, row restoreDrillPolicyPlanResult, options restoreDrillPolicyVerifyOptions, batch *restoreDrillPolicyBatch) restoreDrillVerifyReceipt {
	verifier := newRestoreDrillVerifier(client, envPullFile{}, target.DatabaseID, row.ScheduleRevision, target.age, options.timeout, options.interval)
	r := &verifier.receipt
	r.Status, r.Code = "blocked", "restore_drill_policy_target_not_ready"
	if ctx.Err() != nil {
		r.Status, r.Code = "interrupted", "restore_drill_policy_verification_interrupted"
		return *r
	}
	if row.Status != "ready" {
		return *r
	}
	r.Code = "restore_drill_policy_receipt_unavailable"
	if !options.dryRun {
		unlock, code := batch.locks.acquire(filepath.Dir(target.VerificationReceipt))
		if unlock == nil {
			r.Code = code
			return *r
		}
		defer unlock()
	}
	file, err := readBoundedEnvPullFile(target.VerificationReceipt, maxRestoreDrillVerificationReceiptBytes)
	if err != nil {
		return *r
	}
	saved, requestID, runID, err := restoreDrillBatchResume(file, client.ProjectOrganization(), target.DatabaseID, row.ScheduleRevision)
	if err != nil {
		r.Code = restoreDrillPolicyErrorCode(err)
		return *r
	}
	r.Status, r.Code = "", ""
	verifier.dryRun = options.dryRun
	if !options.dryRun {
		verifier.checkpoint = file
	}
	verifier.admissions = &batch.admissions
	verifier.onWait = options.onWait
	if options.requestKey != "" {
		identity := strings.Join([]string{"gregale-postgres-drill-policy-v1", options.requestKey, client.ProjectOrganization(), target.DatabaseID, row.ScheduleRevision}, ":")
		verifier.admissionRequestID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(identity)).String()
	}
	if options.recover {
		if saved.Passed {
			runID = saved.RunID
		}
		verifier.recover(ctx, requestID, runID)
	} else {
		verifier.verify(ctx, requestID, runID)
	}
	// Keep a passing review receipt if a refresh blocked before saving any
	// new progress. The release gate still checks live freshness separately.
	if !options.dryRun && (!saved.Passed || r.Passed || !bytes.Equal(file.data, verifier.checkpoint.data)) {
		_ = verifier.finishReceipt(ctx)
	}
	return *r
}

func restoreDrillBatchResume(file envPullFile, org, database, revision string) (restoreDrillVerifyReceipt, string, string, error) {
	if !file.exists() {
		return restoreDrillVerifyReceipt{}, "", "", nil
	}
	saved, err := decodeRestoreDrillVerificationReceipt(file.data)
	if err != nil {
		return saved, "", "", err
	}
	if saved.SourceDatabaseID != database || saved.Organization != org || saved.ScheduleRevision != revision {
		return saved, "", "", restoreDrillVerificationReceiptTargetMismatch("The saved receipt differs from the plan's database, organization, or schedule revision.")
	}
	if saved.ReceiptWriteFailed || saved.Passed != (saved.Status == "passed") {
		return saved, "", "", invalidRestoreDrillVerificationReceipt("Use a saved schedule verification receipt with a consistent status.")
	}
	switch saved.Status {
	case "passed":
		return saved, "", "", saved.validatePassing()
	case "blocked", "failed", "interrupted":
		if len(saved.ResumeCommandArgs) == 0 {
			return saved, "", "", nil
		}
		if saved.RequestID != "" {
			request := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: saved.RequestID, ScheduleRevision: revision}
			if request.Validate() == nil && request.RunID(database) == saved.RunID {
				return saved, saved.RequestID, "", nil
			}
		} else if validPostgresRestoreDrillRunID(saved.RunID) {
			return saved, "", saved.RunID, nil
		}
	}
	return saved, "", "", invalidRestoreDrillVerificationReceipt("Use a saved verification receipt with a valid request or run identity.")
}
