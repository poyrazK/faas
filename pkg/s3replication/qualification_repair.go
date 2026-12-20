package s3replication

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func (r qualificationRun) repairs(ctx context.Context, e *QualificationEvidence, large qualificationObject) error {
	if err := r.checkEnrolledBackends(ctx, *e); err != nil {
		return err
	}
	request, job, err := r.queueMissingRepair(ctx, large)
	if err != nil {
		return err
	}
	fault := &qualificationRepairAck{Placement: r.Placement, repairID: job.ID}
	first := Worker{Store: r.Store, Placement: fault}
	pending, err := r.drainRepair(ctx, first, request, job.ID, "", func() bool { return fault.completed.ID != "" })
	if err != nil {
		return err
	}
	completed := fault.completed
	if !immutableID(completed.ID) || !immutableID(completed.VersionID) || completed.VersionID == large.Target.ID ||
		pending.Upload != completed.ID || pending.TargetVersion != "" ||
		(pending.Code != "multipart_completion_unavailable" && pending.Code != "multipart_session_unavailable") {
		return errors.New("lost repair acknowledgment did not leave the original session pending")
	}
	replacement := Worker{Store: r.Store, Placement: r.Placement}
	result, err := r.drainRepair(ctx, replacement, request, job.ID, "completed", nil)
	if err != nil {
		return err
	}
	if result.Upload != completed.ID || result.TargetVersion != completed.VersionID {
		return errors.New("replacement worker did not recover the original repair session and version")
	}
	target := Version{ID: completed.VersionID, ETag: completed.ETag}
	count, err := r.requireOnlyReplica(ctx, large, target)
	if err != nil {
		return err
	}
	if err := r.verifyVersion(ctx, large, target); err != nil {
		return fmt.Errorf("verify repaired replica: %w", err)
	}
	original, err := r.readWork(ctx, large.Key, large.ID)
	if err != nil || original.State != "completed" || original.TargetVersion != large.Target.ID {
		return errors.Join(errors.New("repair changed the original replication record"), err)
	}
	e.Samples = append(e.Samples, result.sample("multipart_repair"))
	e.Repair = QualificationRepairEvidence{
		SourceSizeBytes: large.Size, AuditID: request.AuditID, RepairID: job.ID,
		CompletionUploadID: completed.ID, MissingVersionID: large.Target.ID, ReplacementVersionID: target.ID,
		DestinationVersions: count, RecoveredCompletion: true,
	}
	if err := r.checkEnrolledBackends(ctx, *e); err != nil {
		return err
	}
	return r.repairConflict(ctx, &e.Repair)
}

func (r qualificationRun) repairConflict(ctx context.Context, evidence *QualificationRepairEvidence) error {
	key := r.policy.Prefix + "repair-conflict"
	source, err := r.put(ctx, key, "", strings.NewReader("qualification replica for conflict testing"))
	if err != nil {
		return err
	}
	if _, err := r.verifyCopy(ctx, r.worker, &source, ""); err != nil {
		return err
	}
	request, job, err := r.queueMissingRepair(ctx, source)
	if err != nil {
		return err
	}
	// Publish through the tracked control API before the queued repair can
	// reserve the destination key. This fixture remains for inspection.
	competing, err := r.putOn(ctx, r.policy.TargetBucket, key, "", strings.NewReader("competing qualification destination version"))
	if err != nil {
		return err
	}
	blocked, err := r.drainRepair(ctx, r.worker, request, job.ID, "blocked", nil)
	if err != nil {
		return err
	}
	if blocked.Code != "destination_conflict" || blocked.Upload != "" || blocked.TargetVersion != "" {
		return errors.New("repair did not block before writing to the occupied destination")
	}
	if _, err := r.requireOnlyReplica(ctx, competing, competing.Version); err != nil {
		return err
	}
	if err := r.verifyVersion(ctx, competing, competing.Version); err != nil {
		return fmt.Errorf("verify preserved competing version: %w", err)
	}
	evidence.ConflictAuditID, evidence.ConflictRepairID = request.AuditID, job.ID
	evidence.CompetingVersionID = competing.ID
	evidence.PreservedConflict = true
	return nil
}

func (r qualificationRun) queueMissingRepair(ctx context.Context, obj qualificationObject) (RepairRequest, RepairResult, error) {
	if err := r.removeReplicaFixture(ctx, obj); err != nil {
		return RepairRequest{}, RepairResult{}, err
	}
	auditor := AuditRunner{Store: r.Store, Placement: r.Placement}
	auditID, err := auditor.Start(ctx, r.policy.ID)
	if err != nil {
		return RepairRequest{}, RepairResult{}, err
	}
	if err := waitQualification(ctx, func() (bool, error) {
		return auditor.RunPage(ctx, r.policy.ID, auditID)
	}); err != nil {
		return RepairRequest{}, RepairResult{}, err
	}
	report, err := r.Store.AuditReport(ctx, r.policy.ID, auditID, "")
	if err != nil {
		return RepairRequest{}, RepairResult{}, err
	}
	if report.CompletedAt == nil || report.Missing != 1 || len(report.Findings) != 1 {
		return RepairRequest{}, RepairResult{}, errors.New("qualification audit did not find exactly one missing replica")
	}
	finding := report.Findings[0]
	if finding.Key != obj.Key || finding.ExpectedVersion != obj.Target.ID || finding.ExpectedDeleteMarker ||
		finding.Code != "missing" || finding.ObservedVersion != "" || finding.ObservedDeleteMarker {
		return RepairRequest{}, RepairResult{}, errors.New("qualification audit did not identify the exact missing destination version")
	}
	request := RepairRequest{PolicyID: r.policy.ID, AuditID: auditID, Key: obj.Key}
	runner := RepairRunner{Store: r.Store, Placement: r.Placement}
	plan, err := runner.Plan(ctx, request, false)
	if err != nil {
		return request, RepairResult{}, err
	}
	if plan.State != "eligible" || plan.ID != "" || plan.SourceVersion != obj.ID || plan.MissingTargetVersion != obj.Target.ID || plan.Size != obj.Size {
		return request, RepairResult{}, errors.New("repair preview did not identify the qualification source and missing replica")
	}
	job, err := runner.Plan(ctx, request, true)
	if err != nil {
		return request, RepairResult{}, err
	}
	if !immutableID(job.ID) || job.State != "pending" || job.SourceVersion != obj.ID || job.MissingTargetVersion != obj.Target.ID {
		return request, RepairResult{}, errors.New("repair apply did not enqueue the previewed replica")
	}
	return request, job, nil
}

func (r qualificationRun) removeReplicaFixture(ctx context.Context, obj qualificationObject) error {
	// The preflight requires empty disposable buckets. Only delete the exact
	// version copied by this run, after checking its identity and history.
	if !strings.HasPrefix(obj.Key, r.policy.Prefix) || obj.Key == r.policy.Prefix ||
		!immutableID(obj.Target.ID) || obj.Target.Deleted {
		return errors.New("qualification deletion must target a copied fixture version")
	}
	if _, err := r.requireOnlyReplica(ctx, obj, obj.Target); err != nil {
		return err
	}
	req := api.ObjectDeletionRequest{ID: uuid.NewString(), Key: obj.Key, VersionID: obj.Target.ID}
	return waitQualification(ctx, func() (bool, error) {
		receipt, err := r.Placement.Client.CreateObjectDeletion(ctx, r.policy.App, r.policy.TargetBucket, req)
		if err != nil {
			return false, err
		}
		if receipt.ID != req.ID || receipt.BucketID != r.policy.TargetBucket || receipt.Key != req.Key || receipt.Selector != req.VersionID {
			return false, errors.New("qualification deletion returned a different fixture receipt")
		}
		switch receipt.State {
		case "prepared", "dispatched":
			return false, nil
		case "completed":
			if receipt.VersionID == req.VersionID && !receipt.DeleteMarker {
				return true, nil
			}
		}
		return false, errors.New("qualification did not remove the exact destination data version")
	})
}

func (r qualificationRun) requireOnlyReplica(ctx context.Context, obj qualificationObject, expected Version) (int, error) {
	page, err := r.Placement.Client.ListObjectBucketVersions(ctx, r.policy.App, r.policy.TargetBucket,
		api.ObjectVersionListRequest{Prefix: obj.Key, Limit: 2})
	if err != nil {
		return 0, err
	}
	if len(page.Items) != 1 || len(page.CommonPrefixes) != 0 || page.NextKeyMarker != "" || page.NextVersionIDMarker != "" {
		return 0, errors.New("qualification expected exactly one destination data version")
	}
	item := page.Items[0]
	if item.Key != obj.Key || !item.IsLatest || item.DeleteMarker ||
		item.VersionID != expected.ID || item.ETag != expected.ETag || item.SizeBytes != obj.Size {
		return 0, errors.New("qualification observed a different destination version")
	}
	return len(page.Items), nil
}

func (r qualificationRun) drainRepair(ctx context.Context, worker Worker, req RepairRequest, id, want string,
	interrupted func() bool,
) (qualificationWork, error) {
	var row qualificationWork
	err := waitQualification(ctx, func() (bool, error) {
		job, err := findRepair(ctx, r.Store.Pool, req)
		if err != nil {
			return false, err
		}
		if job.ID.String() != id {
			return false, errors.New("qualification repair changed job identity")
		}
		row = qualificationWork{State: job.State, Code: job.ErrorCode, Upload: job.UploadID.String(),
			TargetVersion: job.TargetVersionID.String(), EnqueuedAt: job.EnqueuedAt.Time}
		if job.FinishedAt.Valid {
			row.FinishedAt = &job.FinishedAt.Time
		}
		if row.State == want {
			if !job.EnqueuedAt.Valid || row.FinishedAt == nil || row.FinishedAt.Before(row.EnqueuedAt) {
				return false, errors.New("terminal repair has invalid timestamps")
			}
			return true, nil
		}
		if row.State != "pending" {
			return false, fmt.Errorf("qualification repair reached %s (%s) before its expected outcome", row.State, row.Code)
		}
		if interrupted != nil && interrupted() {
			return true, nil
		}
		_, err = worker.RunOnce(ctx, r.policy.ID)
		return false, err
	})
	return row, err
}

type qualificationRepairAck struct {
	Placement
	repairID  string
	completed api.ObjectMultipartUpload
}

func (p *qualificationRepairAck) CompleteMultipart(ctx context.Context, w Work, parts []api.ObjectMultipartCompletedPart) (api.ObjectMultipartUpload, error) {
	upload, err := p.Placement.CompleteMultipart(ctx, w, parts)
	return p.hideCompleted(w, upload, err)
}

func (p *qualificationRepairAck) GetMultipart(ctx context.Context, w Work) (api.ObjectMultipartUpload, error) {
	upload, err := p.Placement.GetMultipart(ctx, w)
	return p.hideCompleted(w, upload, err)
}

func (p *qualificationRepairAck) hideCompleted(w Work, upload api.ObjectMultipartUpload, err error) (api.ObjectMultipartUpload, error) {
	if err == nil && w.Repair != nil && w.Repair.ID == p.repairID && upload.State == "completed" && p.completed.ID == "" {
		p.completed = upload
		return api.ObjectMultipartUpload{}, errQualificationInterruption
	}
	return upload, err
}
