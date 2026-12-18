package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const maxAuditRestoreReportBytes = 128 << 20

type auditRestoreTarget struct {
	Name      string              `json:"name"`
	Prefix    *string             `json:"prefix"`
	MaxAge    string              `json:"max_age"`
	Status    string              `json:"status"`
	Snapshot  *vaultAuditSnapshot `json:"snapshot"`
	Integrity *struct {
		Status          string `json:"status"`
		Complete        bool   `json:"complete"`
		ExpectedObjects *int   `json:"expected_objects"`
		VerifiedObjects int    `json:"verified_objects"`
	} `json:"integrity"`
}

func readAuditRestoreTarget(path, name, vaultScope string, now time.Time) (*auditRestoreTarget, error) {
	body, err := readSnapshotFile(path, "vault audit report", maxAuditRestoreReportBytes)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(body) {
		return nil, errors.New("vault audit report must contain valid UTF-8")
	}
	var report struct {
		VaultScopeSHA256 string               `json:"vault_scope_sha256"`
		CheckedAt        time.Time            `json:"checked_at"`
		Complete         bool                 `json:"complete"`
		Targets          []auditRestoreTarget `json:"targets"`
	}
	if err := json.Unmarshal(body, &report); err != nil {
		return nil, fmt.Errorf("decode vault audit report: %w", err)
	}
	if !report.Complete || report.CheckedAt.IsZero() || report.CheckedAt.After(now) {
		return nil, errors.New("vault audit report requires a complete scan and valid check time")
	}
	if report.VaultScopeSHA256 != vaultScope {
		return nil, errors.New("vault audit report belongs to a different vault or lacks a vault identity")
	}
	if len(report.Targets) > maxVaultAuditTargets {
		return nil, errors.New("vault audit report exceeds the target limit")
	}
	var target *auditRestoreTarget
	for i := range report.Targets {
		if report.Targets[i].Name == name {
			if target != nil {
				return nil, fmt.Errorf("vault audit report contains duplicate targets named %q", name)
			}
			target = &report.Targets[i]
		}
	}
	if target == nil {
		return nil, fmt.Errorf("vault audit report has no target named %q", name)
	}
	if target.Status != "fresh" {
		return nil, fmt.Errorf("audit target %q was not fresh", name)
	}
	integrity := target.Integrity
	if integrity == nil || integrity.Status != "verified" || !integrity.Complete || integrity.ExpectedObjects == nil ||
		*integrity.ExpectedObjects < 0 || *integrity.ExpectedObjects > maxSnapshotObjects || integrity.VerifiedObjects != *integrity.ExpectedObjects {
		return nil, fmt.Errorf("audit target %q requires a complete, successful integrity check", name)
	}
	snapshot := target.Snapshot
	if snapshot == nil || !validSnapshotID(snapshot.SnapshotID) || !objectchecksum.ValidPart("SHA256", snapshot.ManifestSHA256) {
		return nil, fmt.Errorf("audit target %q lacks a valid snapshot ID or manifest checksum", name)
	}
	if target.Prefix == nil || !validSnapshotSourcePrefix(*target.Prefix) ||
		!validSnapshotSourcePrefix(snapshot.SourcePrefix) || !strings.HasPrefix(*target.Prefix, snapshot.SourcePrefix) {
		return nil, fmt.Errorf("audit target %q has an invalid or uncovered source prefix", name)
	}
	if snapshot.RecoveryPoint.IsZero() || snapshot.FinishedAt.Before(snapshot.RecoveryPoint) || snapshot.FinishedAt.After(report.CheckedAt) {
		return nil, fmt.Errorf("audit target %q has invalid recovery timestamps", name)
	}
	maxAge, err := time.ParseDuration(target.MaxAge)
	if err != nil || maxAge <= 0 {
		return nil, fmt.Errorf("audit target %q has invalid max_age", name)
	}
	if snapshot.RecoveryPoint.Before(now.Add(-maxAge)) {
		return nil, fmt.Errorf("audit target %q is stale for max_age %s", name, target.MaxAge)
	}
	return target, nil
}

func (t auditRestoreTarget) checkManifest(manifest snapshotManifest, exactKeys bool) error {
	snapshot := t.Snapshot
	if manifest.SourceBucketSHA256 == "" || snapshot.SourcePrefix != manifest.SourcePrefix || !snapshot.FinishedAt.Equal(manifest.FinishedAt) ||
		!snapshot.RecoveryPoint.Equal(manifest.recoveryPoint()) || !snapshot.AsOf.Equal(manifest.AsOf) {
		return fmt.Errorf("audit target %q does not match the snapshot's recorded recovery point or coverage", t.Name)
	}
	if !exactKeys && *t.Integrity.ExpectedObjects != len(manifest.Objects) {
		return fmt.Errorf("audit target %q has a different object count than the pinned snapshot selection", t.Name)
	}
	return nil
}
