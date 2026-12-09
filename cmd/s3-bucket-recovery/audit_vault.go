package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxVaultAuditPolicyBytes = 1 << 20
	maxVaultAuditTargets     = 1000
)

type vaultAuditTarget struct {
	Name           string `json:"name"`
	SourceEndpoint string `json:"source_endpoint"`
	SourceRegion   string `json:"source_region"`
	SourceBucket   string `json:"source_bucket"`
	Prefix         string `json:"prefix"`
	MaxAge         string `json:"max_age"`

	sourceScope string
	maxAge      time.Duration
}

type vaultAuditReport struct {
	VaultScopeSHA256 string                        `json:"vault_scope_sha256"`
	CheckedAt        time.Time                     `json:"checked_at"`
	Complete         bool                          `json:"complete"`
	Targets          []vaultAuditTargetReport      `json:"targets"`
	Incomplete       []string                      `json:"incomplete,omitempty"`
	Invalid          []string                      `json:"invalid,omitempty"`
	Verification     *vaultAuditVerificationReport `json:"verification,omitempty"`
}

type vaultAuditTargetReport struct {
	Name         string                     `json:"name"`
	SourceBucket string                     `json:"source_bucket"`
	Prefix       string                     `json:"prefix"`
	MaxAge       string                     `json:"max_age"`
	Status       string                     `json:"status"`
	Snapshot     *vaultAuditSnapshot        `json:"snapshot,omitempty"`
	Integrity    *vaultAuditTargetIntegrity `json:"integrity,omitempty"`
}

type vaultAuditSnapshot struct {
	SnapshotID     string    `json:"snapshot_id"`
	SourcePrefix   string    `json:"source_prefix"`
	RecoveryPoint  time.Time `json:"recovery_point"`
	FinishedAt     time.Time `json:"finished_at"`
	AsOf           time.Time `json:"as_of,omitzero"`
	ManifestSHA256 string    `json:"manifest_sha256"`

	objects int
	bytes   int64
}

func runVaultAudit(ctx context.Context, args []string, output io.Writer) error {
	fs := flag.NewFlagSet("audit-vault", flag.ContinueOnError)
	var vault bucket
	addVaultFlags(fs, &vault)
	var trustedKey ed25519.PublicKey
	addTrustedPublicKeyFlag(fs, &trustedKey)
	policyPath := fs.String("policy", "", "JSON file defining required sources, prefixes, and maximum recovery point ages")
	pageSize := fs.Int("page-size", defaultSnapshotListingPageSize, "maximum vault listing entries per page")
	verifyObjects := fs.Bool("verify-objects", false, "verify the contents and metadata of selected snapshots")
	verifyScope := fs.String("verify-scope", "snapshots", "object verification scope: snapshots or targets")
	checkpointDir := fs.String("checkpoint-dir", "", "private directory for reusable object verification checkpoints")
	var bounds limits
	addRecoveryBoundsFlags(fs, &bounds)
	workers := fs.Int("workers", 1, fmt.Sprintf("concurrent object checks with --verify-objects (1-%d)", maxSnapshotWorkers))
	timeout := fs.Duration("timeout", 30*time.Minute, "whole-run timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *pageSize < 1 || *pageSize > maxSnapshotListingPageSize || *timeout <= 0 ||
		bounds.objects < 1 || bounds.objects > maxSnapshotObjects || bounds.bytes < 1 {
		return errors.New("invalid vault audit arguments or bounds")
	}
	if *workers < 1 || *workers > maxSnapshotWorkers {
		return fmt.Errorf("--workers must be between 1 and %d", maxSnapshotWorkers)
	}
	if *checkpointDir != "" && !*verifyObjects {
		return errors.New("--checkpoint-dir requires --verify-objects")
	}
	switch *verifyScope {
	case "snapshots":
	case "targets":
		if !*verifyObjects {
			return errors.New("--verify-scope targets requires --verify-objects")
		}
	default:
		return errors.New("--verify-scope must be snapshots or targets")
	}
	if *policyPath == "" {
		return errors.New("audit-vault requires --policy")
	}
	targets, err := readVaultAuditPolicy(*policyPath)
	if err != nil {
		return fmt.Errorf("read vault audit policy: %w", err)
	}
	v, err := openStore(vault, "GREGALE_S3_VAULT_")
	if err != nil {
		return fmt.Errorf("vault: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report, err := auditVault(ctx, v, int32(*pageSize), targets, time.Now().UTC(), trustedKey)
	if *verifyObjects {
		options := vaultAuditVerificationOptions{
			bound: bounds, trustedKey: trustedKey, workers: *workers, checkpointDir: *checkpointDir,
			targetPrefixes: *verifyScope == "targets",
		}
		err = errors.Join(err, verifyVaultAudit(ctx, v, &report, options))
	}
	return errors.Join(err, json.NewEncoder(output).Encode(report))
}

func readVaultAuditPolicy(path string) ([]vaultAuditTarget, error) {
	body, err := readSnapshotFile(path, "vault audit policy", maxVaultAuditPolicyBytes)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(body) {
		return nil, errors.New("vault audit policy must contain valid UTF-8")
	}
	var policy struct {
		Targets []vaultAuditTarget `json:"targets"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("vault audit policy must contain one JSON document")
	}
	if len(policy.Targets) == 0 || len(policy.Targets) > maxVaultAuditTargets {
		return nil, fmt.Errorf("vault audit policy requires 1 to %d targets", maxVaultAuditTargets)
	}
	seen := make(map[string]bool, len(policy.Targets))
	for i := range policy.Targets {
		target := &policy.Targets[i]
		if strings.TrimSpace(target.Name) == "" || seen[target.Name] {
			return nil, fmt.Errorf("target %d requires a unique name", i+1)
		}
		seen[target.Name] = true
		if target.SourceRegion == "" {
			target.SourceRegion = "us-east-1"
		}
		source := bucket{endpoint: target.SourceEndpoint, region: target.SourceRegion, name: target.SourceBucket}
		if _, err := bucketEndpoint(source); err != nil {
			return nil, fmt.Errorf("target %q source: %w", target.Name, err)
		}
		if !validSnapshotSourcePrefix(target.Prefix) {
			return nil, fmt.Errorf("target %q has an invalid prefix", target.Name)
		}
		target.maxAge, err = time.ParseDuration(target.MaxAge)
		if err != nil || target.maxAge <= 0 {
			return nil, fmt.Errorf("target %q requires a positive max_age such as 24h", target.Name)
		}
		target.sourceScope = snapshotBucketScope(source)
	}
	return policy.Targets, nil
}

func auditVault(ctx context.Context, vault store, pageSize int32, targets []vaultAuditTarget, now time.Time, trustedKey ed25519.PublicKey) (vaultAuditReport, error) {
	report := vaultAuditReport{
		VaultScopeSHA256: vault.scopeSHA256, CheckedAt: now.UTC(), Targets: make([]vaultAuditTargetReport, len(targets)),
	}
	targetsBySource := make(map[string][]int)
	best := make([]*vaultAuditSnapshot, len(targets))
	for i, target := range targets {
		targetsBySource[target.sourceScope] = append(targetsBySource[target.sourceScope], i)
		report.Targets[i] = vaultAuditTargetReport{
			Name: target.Name, SourceBucket: target.SourceBucket, Prefix: target.Prefix,
			MaxAge: target.MaxAge, Status: "unknown",
		}
	}
	scan, err := walkSnapshotManifests(ctx, vault, pageSize, "", true, trustedKey, func(manifest snapshotManifest, total int64) {
		matches := targetsBySource[manifest.SourceBucketSHA256]
		if len(matches) == 0 || manifest.FinishedAt.After(now) {
			return
		}
		candidate := &vaultAuditSnapshot{
			SnapshotID: manifest.ID, SourcePrefix: manifest.SourcePrefix, RecoveryPoint: manifest.recoveryPoint(),
			FinishedAt: manifest.FinishedAt.UTC(), AsOf: manifest.AsOf.UTC(),
			ManifestSHA256: manifest.manifestSHA256, objects: len(manifest.Objects), bytes: total,
		}
		for _, i := range matches {
			if strings.HasPrefix(targets[i].Prefix, manifest.SourcePrefix) && candidate.newerThan(best[i]) {
				best[i] = candidate
			}
		}
	})
	report.Incomplete, report.Invalid = scan.incomplete, scan.invalid
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return report, fmt.Errorf("audit vault: %w", err)
	}
	report.Complete = true

	var failures int
	for i := range report.Targets {
		result := &report.Targets[i]
		result.Snapshot = best[i]
		switch {
		case best[i] == nil:
			result.Status = "missing"
			failures++
		case best[i].RecoveryPoint.Before(now.Add(-targets[i].maxAge)):
			result.Status = "stale"
			failures++
		default:
			result.Status = "fresh"
		}
	}
	if failures != 0 {
		return report, fmt.Errorf("vault audit found missing or stale coverage for %d of %d targets", failures, len(targets))
	}
	return report, nil
}

func (s *vaultAuditSnapshot) newerThan(other *vaultAuditSnapshot) bool {
	if other == nil {
		return true
	}
	if !s.RecoveryPoint.Equal(other.RecoveryPoint) {
		return s.RecoveryPoint.After(other.RecoveryPoint)
	}
	if !s.FinishedAt.Equal(other.FinishedAt) {
		return s.FinishedAt.After(other.FinishedAt)
	}
	return s.SnapshotID < other.SnapshotID
}
