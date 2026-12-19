package s3replication

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// QualificationRunner exercises a newly enrolled policy over two explicitly
// supplied disposable placements. It keeps the policy paused after the run.
type QualificationRunner struct {
	Store     Store
	Placement APIPlacement
	Progress  func(string)
}

type qualificationRun struct {
	QualificationRunner
	policy         Policy
	worker         Worker
	sourcePutLimit int64
}

func (r QualificationRunner) Run(ctx context.Context, policy Policy, commit string) (e QualificationEvidence, err error) {
	if err := policy.Validate(); err != nil {
		return e, err
	}
	if policy.Prefix != "replication-qualification/"+policy.ID+"/" || !validQualificationHex(commit, 20) {
		return e, errors.New("qualification requires a fresh run prefix and a full candidate Git commit")
	}
	e = QualificationEvidence{SchemaVersion: qualificationVersion, CandidateCommit: commit,
		PolicyID: policy.ID, StartedAt: time.Now().UTC()}
	run := qualificationRun{QualificationRunner: r, policy: policy, worker: Worker{Store: r.Store, Placement: r.Placement}}
	if err := run.preflight(ctx, &e); err != nil {
		return e, fmt.Errorf("qualification preflight: %w", err)
	}

	if r.Progress != nil {
		r.Progress("Seeding version history for a multi-page backfill.")
	}
	firstKey, cleanKey := policy.Prefix+"a-history", policy.Prefix+"z-baseline"
	var behind qualificationObject
	for i := range backfillPageSize + 1 {
		behind, err = run.put(ctx, firstKey, behind.ETag, strings.NewReader(fmt.Sprintf("version %03d", i)))
		if err != nil {
			return e, fmt.Errorf("seed backfill history: %w", err)
		}
	}
	baseline, err := run.put(ctx, cleanKey, "", strings.NewReader("pre-enrollment baseline"))
	if err != nil {
		return e, fmt.Errorf("seed pre-enrollment baseline: %w", err)
	}
	if err := r.Store.Enroll(ctx, policy); err != nil {
		return e, fmt.Errorf("enroll qualification pair: %w", err)
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if stopErr := r.Store.SetEnabled(stop, policy.ID, false); stopErr != nil {
			err = errors.Join(err, fmt.Errorf("pause qualification policy: %w", stopErr))
		}
	}()
	if err := run.checkEnrolledBackends(ctx, e); err != nil {
		return e, err
	}
	if err := r.Store.EnableDeleteMarkers(ctx, policy.ID); err != nil {
		return e, err
	}
	if err := run.backfill(ctx, &e, behind, &baseline); err != nil {
		return e, fmt.Errorf("qualify backfill restart: %w", err)
	}
	if r.Progress != nil {
		r.Progress("Interrupting multipart replication after a verified part checkpoint.")
	}
	large, err := run.multipart(ctx, &e)
	if err != nil {
		return e, fmt.Errorf("qualify multipart restart: %w", err)
	}
	if r.Progress != nil {
		r.Progress("Checking marker recovery, retained versions, and recreation.")
	}
	if err := run.markers(ctx, &e, baseline); err != nil {
		return e, fmt.Errorf("qualify delete marker recovery: %w", err)
	}
	if r.Progress != nil {
		r.Progress("Auditing and repairing a missing multipart replica, then checking a competing destination write.")
	}
	if err := run.repairs(ctx, &e, large); err != nil {
		return e, fmt.Errorf("qualify replica repair: %w", err)
	}
	status, err := r.Store.Status(ctx, policy.ID)
	if err != nil {
		return e, err
	}
	if status.Pending != 0 || status.Blocked != 0 {
		return e, errors.New("qualification left unsettled replication work")
	}
	if err := run.checkEnrolledBackends(ctx, e); err != nil {
		return e, err
	}
	e.CompletedAt = time.Now().UTC()
	return e, e.validate(commit, e.Source, e.Target)
}

func (r qualificationRun) backfill(ctx context.Context, e *QualificationEvidence, behind qualificationObject, baseline *qualificationObject) error {
	scanner := BackfillRunner{Store: r.Store, Placement: r.Placement}
	if done, err := scanner.RunPage(ctx, r.policy.ID); done || err != nil {
		return errors.Join(errors.New("expected an incomplete first inventory page"), err)
	}
	checkpoint, err := r.Store.readBackfill(ctx, r.policy.ID)
	if err != nil || checkpoint.pages != 1 || checkpoint.cursor.key != behind.Key {
		return errors.Join(errors.New("first page did not checkpoint the seeded history"), err)
	}
	latest, err := r.put(ctx, behind.Key, behind.ETag, strings.NewReader("overwrite behind the saved cursor"))
	if err != nil {
		return err
	}
	// Reconstruct the scanner so its only continuation is the saved cursor.
	restarted := BackfillRunner{Store: r.Store, Placement: r.Placement}
	if err := waitQualification(ctx, func() (bool, error) {
		return restarted.RunPage(ctx, r.policy.ID)
	}); err != nil {
		return err
	}
	b, err := r.Store.backfillStatus(ctx, r.policy.ID)
	if err != nil || b == nil || b.EnumerationCompletedAt == nil || b.Pages < 2 {
		return errors.Join(errors.New("replacement scanner did not finish a multi-page enumeration"), err)
	}
	e.BackfillPages = b.Pages
	if _, err := r.drain(ctx, r.worker, behind.Key, behind.ID, "superseded"); err != nil {
		return err
	}
	if _, err := r.verifyCopy(ctx, r.worker, baseline, ""); err != nil {
		return err
	}
	sample, err := r.verifyCopy(ctx, r.worker, &latest, "backfill_overwrite")
	if err == nil {
		e.Samples = append(e.Samples, sample)
	}
	return err
}

func (r qualificationRun) markers(ctx context.Context, e *QualificationEvidence, baseline qualificationObject) error {
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: baseline.Key, ExpectedCurrentVersionID: baseline.ID}
	var sourceMarker string
	if err := waitQualification(ctx, func() (bool, error) {
		receipt, err := r.Placement.Client.CreateObjectDeletion(ctx, r.policy.App, r.policy.SourceBucket, req)
		if err != nil {
			return false, err
		}
		if receipt.ID != req.ID || receipt.BucketID != r.policy.SourceBucket || receipt.Key != baseline.Key || receipt.Selector != "" {
			return false, errors.New("source delete returned a different receipt")
		}
		switch receipt.State {
		case "prepared", "dispatched":
			return false, nil
		case "completed":
			if receipt.DeleteMarker && immutableID(receipt.VersionID) {
				sourceMarker = receipt.VersionID
				return true, nil
			}
		}
		return false, errors.New("source delete did not create an immutable marker")
	}); err != nil {
		return err
	}

	fault := &qualificationMarkerAck{Placement: r.Placement}
	first := Worker{Store: r.Store, Placement: fault}
	if err := r.interrupt(ctx, first, baseline.Key, sourceMarker, func() bool { return fault.receipt.State == "completed" }); err != nil {
		return err
	}
	row, err := r.readWork(ctx, baseline.Key, sourceMarker)
	if err != nil || row.State != "pending" || row.DeleteReceipt != fault.receipt.ID {
		return errors.Join(errors.New("marker attempt did not preserve its original deletion receipt"), err)
	}
	marker, err := r.drain(ctx, r.worker, baseline.Key, sourceMarker, "completed")
	if err != nil || marker.TargetVersion != fault.receipt.VersionID || marker.DeleteReceipt != fault.receipt.ID {
		return errors.Join(errors.New("replacement worker did not recover the exact original marker"), err)
	}
	if err := r.requireCurrent(ctx, baseline.Key, Version{ID: marker.TargetVersion, Deleted: true}); err != nil {
		return err
	}
	if err := r.verifyVersion(ctx, baseline, baseline.Target); err != nil {
		return fmt.Errorf("read retained destination version: %w", err)
	}
	e.Samples = append(e.Samples, marker.sample("delete_marker"))
	recreated, err := r.put(ctx, baseline.Key, "", strings.NewReader("object recreated after its marker"))
	if err != nil {
		return err
	}
	sample, err := r.verifyCopy(ctx, r.worker, &recreated, "recreate")
	if err != nil {
		return err
	}
	e.Samples = append(e.Samples, sample)
	if err := r.rejectStaleDelete(ctx, recreated, baseline.Target.ID); err != nil {
		return err
	}
	e.StaleDeleteRejected = true
	count, err := r.countMarkers(ctx, baseline.Key, marker.TargetVersion)
	if err != nil {
		return err
	}
	e.DestinationMarkers = count
	return nil
}

func waitQualification(ctx context.Context, step func() (bool, error)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		done, err := step()
		if done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
