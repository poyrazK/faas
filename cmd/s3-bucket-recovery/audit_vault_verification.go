package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type vaultAuditVerificationReport struct {
	Status          string                       `json:"status"`
	Reason          string                       `json:"reason,omitempty"`
	Scope           string                       `json:"scope,omitempty"`
	ExpectedObjects int                          `json:"expected_objects"`
	ExpectedBytes   int64                        `json:"expected_bytes"`
	ReusedObjects   int                          `json:"reused_objects"`
	ReusedBytes     int64                        `json:"reused_bytes"`
	Snapshots       []snapshotVerificationReport `json:"snapshots"`
}

type vaultAuditVerificationOptions struct {
	bound          limits
	trustedKey     ed25519.PublicKey
	workers        int
	checkpointDir  string
	targetPrefixes bool
}

type vaultAuditVerificationSelection struct {
	snapshot      *vaultAuditSnapshot
	targetIndices []int
	prefixes      []string
	manifest      *snapshotManifest
	objects       int
	bytes         int64
}

func verifyVaultAudit(ctx context.Context, vault store, audit *vaultAuditReport, options vaultAuditVerificationOptions) error {
	report := &vaultAuditVerificationReport{Status: "skipped", Snapshots: []snapshotVerificationReport{}}
	if options.targetPrefixes {
		report.Scope = "targets"
	}
	audit.Verification = report
	for i := range audit.Targets {
		audit.Targets[i].Integrity = &vaultAuditTargetIntegrity{Status: "skipped"}
	}
	verificationStarted := false
	defer func() {
		finishUncheckedAuditTargets(audit, verificationStarted && ctx.Err() != nil)
	}()
	if !audit.Complete {
		report.Reason = "incomplete_scan"
		return nil
	}

	indices := make(map[string]int)
	selected := make([]vaultAuditVerificationSelection, 0, len(audit.Targets))
	for i, target := range audit.Targets {
		snapshot := target.Snapshot
		if snapshot == nil {
			continue
		}
		index, seen := indices[snapshot.SnapshotID]
		if !seen {
			index = len(selected)
			indices[snapshot.SnapshotID] = index
			selected = append(selected, vaultAuditVerificationSelection{
				snapshot: snapshot, objects: snapshot.objects, bytes: snapshot.bytes,
			})
		}
		selected[index].targetIndices = append(selected[index].targetIndices, i)
		if options.targetPrefixes {
			selected[index].prefixes = append(selected[index].prefixes, target.Prefix)
		}
	}
	if len(selected) == 0 {
		report.Reason = "no_snapshots"
		return nil
	}
	var total limits
	for i := range selected {
		selection := &selected[i]
		if options.targetPrefixes {
			remaining := limits{objects: options.bound.objects - total.objects, bytes: options.bound.bytes - total.bytes}
			if err := selection.loadTargetObjects(ctx, vault, remaining, options.manifestChecks(selection.snapshot)); err != nil {
				result := selection.result()
				result.Issues = append(result.Issues, snapshotVerificationIssue{Reason: "manifest_error"})
				result.finish()
				selection.recordUnavailableIntegrity(audit.Targets, result.Issues)
				report.Status, report.Reason = "failed", "selection_error"
				report.Snapshots = append(report.Snapshots, result)
				return fmt.Errorf("select objects in audit snapshot %s: %w", selection.snapshot.SnapshotID, err)
			}
		}
		total.objects += selection.objects
		total.bytes += selection.bytes
	}
	report.ExpectedObjects, report.ExpectedBytes = total.objects, total.bytes
	if report.ExpectedObjects > options.bound.objects || report.ExpectedBytes > options.bound.bytes {
		report.Reason = "budget_exceeded"
		return fmt.Errorf("vault audit verification exceeds the combined object or byte limit (%d objects, %d bytes selected)", report.ExpectedObjects, report.ExpectedBytes)
	}
	if options.checkpointDir != "" {
		options.checkpointDir = filepath.Clean(options.checkpointDir)
		if err := prepareAuditCheckpointDirectory(options.checkpointDir); err != nil {
			report.Reason = "checkpoint_error"
			return fmt.Errorf("prepare audit checkpoint directory: %w", err)
		}
	}

	var failures []error
	verificationStarted = true
	for _, selection := range selected {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		result := selection.result()
		observed := false
		result.observeObjects = func(objects []snapshotEntry, outcomes []snapshotVerificationResult, firstIssue int) {
			observed = true
			selection.recordTargetIntegrity(audit.Targets, objects, outcomes, firstIssue)
		}
		if err := options.verifySnapshot(ctx, vault, selection, &result); err != nil {
			failures = append(failures, fmt.Errorf("verify audit snapshot %s: %w", selection.snapshot.SnapshotID, err))
		}
		result.observeObjects = nil
		if !observed {
			selection.recordUnavailableIntegrity(audit.Targets, result.Issues)
		}
		result.finish()
		report.ReusedObjects += result.ReusedObjects
		report.ReusedBytes += result.ReusedBytes
		report.Snapshots = append(report.Snapshots, result)
	}
	if len(failures) != 0 {
		report.Status = "failed"
		return errors.Join(failures...)
	}
	report.Status = "verified"
	return nil
}

func (s vaultAuditVerificationSelection) result() snapshotVerificationReport {
	return snapshotVerificationReport{
		recoveryReport: recoveryReport{SnapshotID: s.snapshot.SnapshotID, StartedAt: time.Now().UTC(), AsOf: s.snapshot.AsOf},
		SourcePrefix:   s.snapshot.SourcePrefix, ExpectedObjects: s.objects, ExpectedBytes: s.bytes,
		VerificationPrefixes: s.prefixes,
	}
}

func (s *vaultAuditVerificationSelection) loadTargetObjects(ctx context.Context, vault store, remaining limits, checks snapshotManifestChecks) error {
	slices.Sort(s.prefixes)
	prefixes := s.prefixes[:0]
	for _, prefix := range s.prefixes {
		if len(prefixes) == 0 || !strings.HasPrefix(prefix, prefixes[len(prefixes)-1]) {
			prefixes = append(prefixes, prefix)
		}
	}
	s.prefixes = prefixes
	s.objects, s.bytes = 0, 0

	manifest, _, err := loadSnapshotManifest(ctx, vault, s.snapshot.SnapshotID, limits{objects: maxSnapshotObjects, bytes: math.MaxInt64}, checks)
	if err != nil {
		return err
	}
	selected := manifest.Objects[:0]
	for _, object := range manifest.Objects {
		for _, prefix := range prefixes {
			if strings.HasPrefix(object.Key, prefix) {
				selected = append(selected, object)
				s.bytes += object.Bytes
				break
			}
		}
	}
	s.objects = len(selected)
	// Retain only the scoped entries and only while the cumulative budget fits.
	if s.objects <= remaining.objects && s.bytes <= remaining.bytes {
		manifest.Objects = append([]snapshotEntry{}, selected...)
		s.manifest = &manifest
	}
	return nil
}

func (o vaultAuditVerificationOptions) manifestChecks(snapshot *vaultAuditSnapshot) snapshotManifestChecks {
	return snapshotManifestChecks{
		trustedKey: o.trustedKey, expectedSHA256: snapshot.ManifestSHA256,
		expectedSHA256Source: "snapshot selected by the vault audit",
	}
}

func (o vaultAuditVerificationOptions) verifySnapshot(ctx context.Context, vault store, selection vaultAuditVerificationSelection, result *snapshotVerificationReport) error {
	snapshot := selection.snapshot
	if o.targetPrefixes && selection.manifest == nil {
		result.Issues = append(result.Issues, snapshotVerificationIssue{Reason: "manifest_error"})
		return errors.New("target verification selection was not prepared")
	}
	var checkpoint *verifyCheckpoint
	if o.checkpointDir != "" {
		key := sha256.Sum256([]byte(vault.scopeSHA256 + "\x00" + snapshot.SnapshotID + "\x00" + snapshot.ManifestSHA256))
		name := snapshot.SnapshotID + "-" + hex.EncodeToString(key[:]) + ".db"
		var err error
		checkpoint, err = openVerifyCheckpoint(filepath.Join(o.checkpointDir, name), vault.scopeSHA256, snapshot.SnapshotID)
		if err != nil {
			result.Issues = append(result.Issues, snapshotVerificationIssue{Reason: "checkpoint_error"})
			return fmt.Errorf("open verification checkpoint: %w", err)
		}
	}
	var err error
	if o.targetPrefixes {
		err = verifyLoadedSnapshot(ctx, vault, *selection.manifest, selection.bytes, result, checkpoint, o.workers)
	} else {
		err = verifySnapshot(ctx, vault, nil, o.bound, result, checkpoint, o.manifestChecks(snapshot), o.workers)
	}
	if checkpoint != nil {
		if closeErr := checkpoint.db.Close(); closeErr != nil {
			result.Verified = false
			result.Issues = append(result.Issues, snapshotVerificationIssue{Reason: "checkpoint_error"})
			err = errors.Join(err, fmt.Errorf("close verification checkpoint: %w", closeErr))
		}
	}
	return err
}

func prepareAuditCheckpointDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return errors.New("audit checkpoints require a private directory")
	}
	return nil
}
