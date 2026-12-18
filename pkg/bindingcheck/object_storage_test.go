package bindingcheck

import (
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
)

func TestObjectStorageOperationRequirements(t *testing.T) {
	for _, required := range []string{"read", "write", "read_write"} {
		for _, evidence := range []string{"", "read", "write", "read_write"} {
			t.Run(required+"/"+evidence, func(t *testing.T) {
				inventory, policy, now := fixture()
				item := &inventory.Bindings[2]
				item.Access = "read_write"
				item.Verification.ObjectStorageMode = evidence
				if evidence == "write" || evidence == "read_write" {
					item.Verification.Checks = append(item.Verification.Checks, api.BindingVerificationCheck{Name: "upload", Status: "passed"}, api.BindingVerificationCheck{Name: "cleanup", Status: "passed"})
				}
				if evidence == "read_write" {
					item.Verification.Checks = append(item.Verification.Checks, api.BindingVerificationCheck{Name: "download", Status: "passed"})
				}
				policy.ObjectStorageRequirements = map[string]string{"ASSETS": required}
				report, err := Evaluate(inventory, policy, now)
				mode := evidence
				if mode == "" {
					mode = "read"
				}
				want := storageModeCovers(mode, required)
				if err != nil || report.Passed != want {
					t.Fatalf("passed=%t want=%t: %+v %v", report.Passed, want, report, err)
				}
				if !want && !slices.Contains(codes(report.Blockers), "object_storage_operations_missing") {
					t.Fatalf("operation blocker missing: %+v", report)
				}
			})
		}
	}
}

func TestObjectStorageRequirementsCannotWaiveMissingOrInvalidEvidence(t *testing.T) {
	for _, scenario := range []string{"missing binding", "wrong scope", "duplicate binding", "wrong permission", "missing cleanup", "duplicate stage", "failed upload", "unknown mode", "legacy with write stages", "stale revision", "expired", "old deployment", "rotation", "missing application ack"} {
		t.Run(scenario, func(t *testing.T) {
			inventory, policy, now := fixture()
			item := &inventory.Bindings[2]
			item.Access = "read_write"
			item.Verification.ObjectStorageMode = "read_write"
			item.Verification.Checks = append(item.Verification.Checks, api.BindingVerificationCheck{Name: "upload", Status: "passed"}, api.BindingVerificationCheck{Name: "cleanup", Status: "passed"}, api.BindingVerificationCheck{Name: "download", Status: "passed"})
			policy.AllowUnsupported = true
			policy.ObjectStorageRequirements = map[string]string{"ASSETS": "read_write"}
			switch scenario {
			case "missing binding":
				inventory.Bindings = inventory.Bindings[:2]
			case "wrong scope":
				item.Scope = "staging"
			case "duplicate binding":
				inventory.Bindings = append(inventory.Bindings, *item)
			case "wrong permission":
				item.Access = "write"
			case "missing cleanup":
				item.Verification.Checks = append(item.Verification.Checks[:6], item.Verification.Checks[7:]...)
			case "duplicate stage":
				item.Verification.Checks[6] = item.Verification.Checks[5]
			case "failed upload":
				item.Verification.Checks[5].Status = "failed"
			case "unknown mode":
				item.Verification.ObjectStorageMode = "future"
			case "legacy with write stages":
				item.Verification.ObjectStorageMode = ""
			case "stale revision":
				item.VerificationStatus = "stale"
			case "expired":
				at := now.Add(-policy.MaxVerificationAge - 1)
				item.Verification.CheckedAt = &at
			case "old deployment":
				item.Verification.DeploymentID = "old"
			case "rotation":
				pending := true
				item.RotationPending = &pending
			case "missing application ack":
				policy.RequireApplicationAck = true
			}
			report, err := Evaluate(inventory, policy, now)
			if err != nil || report.Passed || len(report.Blockers) == 0 {
				t.Fatalf("invalid evidence passed: %+v %v", report, err)
			}
		})
	}
}

func TestObjectStorageWriteEvidenceWithoutNewPolicy(t *testing.T) {
	inventory, policy, now := fixture()
	item := &inventory.Bindings[2]
	item.Verification.ObjectStorageMode = "write"
	item.Verification.Checks = append(item.Verification.Checks, api.BindingVerificationCheck{Name: "upload", Status: "passed"}, api.BindingVerificationCheck{Name: "cleanup", Status: "passed"})
	report, err := Evaluate(inventory, policy, now)
	if err != nil || !report.Passed {
		t.Fatalf("valid write canary rejected by generic gate: %+v %v", report, err)
	}
	policy.ObjectStorageRequirements = map[string]string{"ASSETS": "delete"}
	if _, err := Evaluate(inventory, policy, now); err == nil {
		t.Fatal("unknown policy accepted")
	}
}

func TestRestoredObjectPolicyRequiresMatchingFreshRead(t *testing.T) {
	spec := objectreadprobe.Spec{Prefix: "ASSETS", Endpoint: "https://s3.gregale.dev",
		Region: "us-east-1", Bucket: "restored", Key: "reports/probe.json", SHA256: "checksum"}
	for _, tc := range []struct{ scenario, blocker string }{
		{"match", ""},
		{"listing only", "restored_object_evidence_missing"},
		{"wrong object", "restored_object_evidence_missing"},
		{"wrong deployment", "verification_deployment_mismatch"},
		{"wrong scope", "verification_scope_mismatch"},
		{"stale", "verification_stale"},
		{"failed", "verification_failed"},
		{"stale age", "verification_expired"},
		{"expired policy", "restored_object_policy_expired"},
		{"wrong generation", "verification_generation_mismatch"},
		{"rotation", "rotation_pending"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			inventory, policy, now := fixture()
			item := &inventory.Bindings[2]
			item.Access = "read_write"
			proof := *item.Verification
			proof.ObjectStorageMode, proof.RestoredObjectFingerprint = api.ObjectStorageRestoredMode, spec.Fingerprint()
			proof.Checks = []api.BindingVerificationCheck{{Name: api.RestoredObjectCheck, Status: "passed"}}
			item.RestoredObjectVerification = &proof
			expires := now.Add(time.Hour)
			switch tc.scenario {
			case "listing only":
				item.RestoredObjectVerification = nil
			case "wrong object":
				proof.RestoredObjectFingerprint = "some other digest"
			case "wrong deployment":
				proof.DeploymentID = "other"
			case "wrong scope":
				proof.Scope = "staging"
			case "stale":
				proof.Result = "stale"
			case "failed":
				proof.Result = "failed"
			case "stale age":
				at := now.Add(-policy.MaxVerificationAge - time.Second)
				proof.CheckedAt = &at
			case "expired policy":
				expires = now.Add(-time.Second)
			case "wrong generation":
				generation := int64(10)
				item.CredentialGeneration, proof.CredentialGeneration = &generation, nil
			case "rotation":
				pending := true
				item.RotationPending = &pending
			}
			policy.ObjectStorageRequirements = map[string]string{"ASSETS": api.RestoredObjectPolicy(spec, expires)}
			report, err := Evaluate(inventory, policy, now)
			if err != nil || report.Passed != (tc.blocker == "") || tc.blocker != "" && !slices.Contains(codes(report.Blockers), tc.blocker) {
				t.Fatalf("unexpected report: %+v, error=%v", report, err)
			}
			if tc.scenario == "listing only" || tc.scenario == "match" {
				stored := api.BindingReleasePolicy{Mode: "enforce", Scope: inventory.VerificationScope,
					MaxVerificationAge: policy.MaxVerificationAge.String(), ObjectStorageRequirements: policy.ObjectStorageRequirements}
				plan, _, _, planErr := VerificationPlan(inventory, stored, now)
				if (planErr == nil) != report.Passed {
					t.Fatalf("unexpected plan: %+v, error=%v", plan, planErr)
				}
				for _, step := range plan {
					if step.Binding == "ASSETS" && (report.Passed && step.Action != "reuse" || !report.Passed && step.Action != "blocked") {
						t.Fatalf("unexpected restored-object plan step: %+v", step)
					}
				}
			}
		})
	}
}
