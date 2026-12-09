package main

import "strings"

type vaultAuditTargetIntegrity struct {
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
	Complete        bool   `json:"complete"`
	ExpectedObjects *int   `json:"expected_objects,omitempty"`
	VerifiedObjects int    `json:"verified_objects"`
	IssueIndices    []int  `json:"issue_indices,omitempty"`
}

func (s vaultAuditVerificationSelection) recordTargetIntegrity(targets []vaultAuditTargetReport, objects []snapshotEntry, outcomes []snapshotVerificationResult, firstIssue int) {
	for _, i := range s.targetIndices {
		target := targets[i]
		integrity := target.Integrity
		expected, decided, issueIndex := 0, 0, firstIssue
		var failed bool
		for j, outcome := range outcomes {
			matches := strings.HasPrefix(objects[j].Key, target.Prefix)
			if matches {
				expected++
				if outcome.verified {
					integrity.VerifiedObjects++
					decided++
				}
			}
			if outcome.issue.Reason != "" {
				if matches {
					integrity.IssueIndices = append(integrity.IssueIndices, issueIndex)
					if outcome.issue.Reason != snapshotObjectReadError {
						failed = true
						decided++
					}
				}
				issueIndex++
			}
		}
		integrity.ExpectedObjects = &expected
		integrity.Complete = decided == expected
		switch {
		case failed:
			integrity.Status = "failed"
		case !integrity.Complete:
			integrity.Status = "incomplete"
		default:
			integrity.Status = "verified"
		}
	}
}

func (s vaultAuditVerificationSelection) recordUnavailableIntegrity(targets []vaultAuditTargetReport, issues []snapshotVerificationIssue) {
	for _, i := range s.targetIndices {
		integrity := targets[i].Integrity
		integrity.Status = "incomplete"
		for j := range issues {
			integrity.IssueIndices = append(integrity.IssueIndices, j)
		}
	}
}

func finishUncheckedAuditTargets(audit *vaultAuditReport, interrupted bool) {
	for _, target := range audit.Targets {
		integrity := target.Integrity
		if integrity.Status != "skipped" {
			continue
		}
		switch {
		case !audit.Complete:
			integrity.Reason = "incomplete_scan"
		case target.Snapshot == nil:
			integrity.Reason = "no_snapshot"
		case interrupted:
			integrity.Status, integrity.Reason = "incomplete", "interrupted"
		case audit.Verification.Reason != "":
			integrity.Reason = audit.Verification.Reason
		default:
			integrity.Reason = "not_checked"
		}
	}
}
