package imaged

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const (
	jobMaterializationBatchSize   = 32
	jobMaterializationLease       = 15 * time.Minute
	jobMaterializationMaxAttempts = 3
	jobMaterializationRetryBase   = 5 * time.Second
	jobMaterializationRetryMax    = 5 * time.Minute
)

// MaterializeJob resolves a job's source OCI reference, builds a complete
// ext4 rootfs, and publishes it under a unique job-attempt key. The source
// reference and live claim are rechecked at publication; a stale artifact is
// never marked ready.
func (h *Handler) MaterializeJob(ctx context.Context, jobID string) error {
	images, ok := h.store.(state.JobImageMaterializationStore)
	if !ok {
		return fmt.Errorf("imaged: job image materialization store unavailable")
	}
	job, err := h.store.JobGetByID(ctx, jobID)
	if err != nil {
		return fmt.Errorf("imaged: load job %s: %w", jobID, err)
	}
	if job.ImageMaterializationStatus == "ready" && job.ImageStorageKey != "" {
		return nil
	}
	if job.ImageMaterializationStatus == "failed" {
		return fmt.Errorf("imaged: job %s image materialization is terminally failed", jobID)
	}
	owner := h.jobMaterializationClaimOwner()
	if claimer, ok := h.store.(state.JobImageMaterializationClaimer); ok {
		if _, ok := h.store.(state.JobImageMaterializationLeaseRenewer); !ok {
			return fmt.Errorf("imaged: job image materialization store cannot renew claim leases")
		}
		claimed, claimErr := claimer.JobClaimImageMaterialization(ctx, jobID, owner, h.jobMaterializationLeaseTTL())
		if claimErr != nil {
			if errors.Is(claimErr, state.ErrNotFound) {
				return nil // another worker owns the live lease, or backoff is active
			}
			return fmt.Errorf("imaged: claim job %s materialization: %w", jobID, claimErr)
		}
		job = claimed
	}
	return h.materializeClaimedJob(ctx, images, job, owner)
}

func (h *Handler) materializeClaimedJob(ctx context.Context, images state.JobImageMaterializationStore, job state.Job, owner string) (err error) {
	if _, claimed := h.store.(state.JobImageMaterializationClaimer); claimed {
		renewer, ok := h.store.(state.JobImageMaterializationLeaseRenewer)
		if !ok {
			return fmt.Errorf("imaged: job image materialization store cannot renew claim leases")
		}
		workCtx, stopRenewal := startJobMaterializationLeaseRenewal(ctx, renewer, job, owner, h.jobMaterializationLeaseTTL())
		defer func() {
			// Work returns nil only after claim-fenced publication succeeds.
			// That atomic write releases the claim, so a concurrent renewal may
			// correctly refuse it. Join the renewer without undoing that success.
			if renewalErr := stopRenewal(); renewalErr != nil && err != nil {
				err = errors.Join(err, fmt.Errorf("imaged: job %s materialization lease renewal failed: %w", job.ID, renewalErr))
			}
		}()
		return h.materializeClaimedJobWork(workCtx, images, job, owner)
	}
	return h.materializeClaimedJobWork(ctx, images, job, owner)
}

func (h *Handler) materializeClaimedJobWork(ctx context.Context, images state.JobImageMaterializationStore, job state.Job, owner string) (err error) {
	started := time.Now()
	outcome := "error"
	defer func() {
		if h.ops != nil {
			if err == nil {
				outcome = "ready"
			} else if job.ImageMaterializationAttempts >= jobMaterializationMaxAttempts {
				outcome = "failed"
			} else {
				outcome = "retry"
			}
			h.ops.ObserveCode("job_materialization", outcome, time.Since(started))
		}
	}()
	if job.ImageRef == "" {
		return h.failJobMaterialization(ctx, images, job, owner, "image_ref is empty")
	}
	mp, ok := h.oci.(oci.ManifestPuller)
	if !ok {
		return h.failJobMaterialization(ctx, images, job, owner,
			fmt.Sprintf("OCI puller %T does not implement ManifestPuller", h.oci))
	}
	ref, err := oci.ParseReference(job.ImageRef)
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, fmt.Sprintf("parse image_ref: %v", err))
	}
	jobAuth, err := h.resolveJobRegistryAuth(ctx, job, ref.APIHost())
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, fmt.Sprintf("registry credential: %v", err))
	}
	if jobAuth != nil {
		defer func() { jobAuth.Password = "" }()
	}

	digest, err := pullDigestWithAuth(ctx, h.oci, job.ImageRef, jobAuth)
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, fmt.Sprintf("resolve image: %v", err))
	}
	resolvedRef := (oci.Reference{Registry: ref.Registry, Repository: ref.Repository, Digest: digest}).String()
	acct, err := h.store.AccountByID(ctx, job.AccountID)
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, fmt.Sprintf("load account: %v", err))
	}
	if shared, ok := h.sharedImageStoreFor(job, acct, jobAuth); ok {
		return h.materializeSharedImage(ctx, images, shared, mp, job, owner, acct.Plan, resolvedRef)
	}
	src, err := h.pullImageRootfsSource(ctx, mp, resolvedRef, jobAuth)
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, err.Error())
	}
	be, err := h.storageFor()
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, fmt.Sprintf("storage backend: %v", err))
	}
	key := storagekey.JobLayerAttempt(job.ID, uuid.NewString())
	if err := h.buildImageRootfs(ctx, mp, be, src, job.Command, acct.Plan, key); err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, err.Error())
	}
	var publishErr error
	_, claimAware := h.store.(state.JobImageMaterializationClaimer)
	if publisher, ok := h.store.(state.JobImageMaterializationPublisher); ok && claimAware {
		publishErr = recordJobImageConfig(ctx, h.store, job, owner, src.config.Entrypoint, src.config.Cmd)
		if publishErr == nil {
			_, publishErr = publisher.JobPublishImageMaterialization(ctx, job.ID, job.ImageRef, owner, job.ImageMaterializationAttempts, digest, key)
		}
	} else if claimAware {
		publishErr = fmt.Errorf("claim-aware job materialization store does not support fenced publication")
	} else {
		_, publishErr = images.JobSetImageMaterialization(ctx, job.ID, job.ImageRef, "ready", digest, key, "")
	}
	if publishErr != nil {
		h.cleanupJobMaterializationArtifact(ctx, be, key, true)
		return fmt.Errorf("imaged: publish job %s materialization state: %w", job.ID, publishErr)
	}
	if cleanupErr := h.cleanupSupersededJobArtifacts(ctx, job.ID, key); cleanupErr != nil {
		h.log.Warn("imaged: cleanup superseded job materialization artifacts", "job", job.ID, "keep_key", key, "err", cleanupErr)
	}
	h.markJobRegistryCredentialUsed(ctx, job, ref.APIHost(), jobAuth)
	h.log.Info("imaged: materialized job image", "job", job.ID, "digest", digest, "key", key)
	return nil
}

// imageRootfsSource is a resolved image ready to be built into a rootfs. Its
// config is the image's own, before any fallback command.
type imageRootfsSource struct {
	ref      string // digest-pinned
	auth     *oci.BasicAuth
	manifest oci.Manifest
	config   oci.ImageConfig
}

func (h *Handler) pullImageRootfsSource(ctx context.Context, mp oci.ManifestPuller, resolvedRef string, auth *oci.BasicAuth) (imageRootfsSource, error) {
	manifest, err := pullManifestWithAuth(ctx, mp, resolvedRef, auth)
	if err != nil {
		return imageRootfsSource{}, fmt.Errorf("pull manifest: %w", err)
	}
	config, err := pullImageConfigWithAuth(ctx, h.oci, resolvedRef, auth)
	if err != nil {
		return imageRootfsSource{}, fmt.Errorf("pull image config: %w", err)
	}
	return imageRootfsSource{ref: resolvedRef, auth: auth, manifest: manifest, config: config}, nil
}

// buildImageRootfs builds src's complete ext4 for plan and stores it, signed,
// at key. A failed build leaves nothing at key.
func (h *Handler) buildImageRootfs(ctx context.Context, mp oci.ManifestPuller, be storage.StorageBackend, src imageRootfsSource, command []string, plan api.Plan, key string) error {
	config := src.config
	// A job's command is staged later in job.json, but BuildFullRootfs also
	// injects the stable app.json contract. Use the job command only when the
	// source image has no command of its own so a valid manifest can be built.
	if len(config.Entrypoint) == 0 && len(config.Cmd) == 0 {
		config.Cmd = append([]string(nil), command...)
	}
	appManifest, err := manifestFromImageConfig(config)
	if err != nil {
		return fmt.Errorf("image config: %w", err)
	}
	repo := repoWithHost(src.ref)
	if repo == "" {
		return errors.New("cannot derive image repository")
	}
	readers := make([]io.Reader, 0, len(src.manifest.Layers))
	for _, layer := range src.manifest.Layers {
		rc, err := pullBlobWithAuth(ctx, mp, repo, layer.Digest, src.auth)
		if err != nil {
			return fmt.Errorf("pull layer %s: %w", layer.Digest, err)
		}
		defer func() { _ = rc.Close() }()
		readers = append(readers, rc)
	}
	if err := h.ensureJobBootBase(ctx); err != nil {
		return err
	}
	if _, err := h.builder.BuildFullRootfs(ctx, rootfs.BuildFullRootfsInput{
		Layers:        readers,
		Manifest:      appManifest,
		GuestInitPath: h.guestInitPath,
		Plan:          plan,
		Storage:       be,
		StorageKey:    key,
	}); err != nil {
		h.cleanupJobMaterializationArtifact(ctx, be, key, false)
		return fmt.Errorf("build ext4: %w", err)
	}
	return nil
}

// ensureJobBootBase stages the generic drive0 jobs boot, which this node may
// lack when no ordinary app was ever deployed to it. Readiness is published
// only after it, through the same gate as plain-image deployments.
func (h *Handler) ensureJobBootBase(ctx context.Context) error {
	if !h.runtimeBaseStagingEnabled {
		return nil
	}
	if _, err := h.EnsureMinimalBase(ctx, oci.ImageArchitecture, os.Getenv); err != nil {
		return fmt.Errorf("ensure job boot base: %w", err)
	}
	return nil
}

// recordJobImageConfig stores the image's ENTRYPOINT and CMD under the same
// claim fence as the publication that follows, so a ready job never carries
// another artifact's config. Stores without the recorder skip it; apid then
// re-queues image runs that need the config.
func recordJobImageConfig(ctx context.Context, store any, job state.Job, owner string, entrypoint, cmd []string) error {
	recorder, ok := store.(state.JobImageConfigRecorder)
	if !ok {
		return nil
	}
	return recorder.JobRecordImageConfig(ctx, job.ID, job.ImageRef, owner, job.ImageMaterializationAttempts, entrypoint, cmd)
}

// MaterializePendingJobs drains the bounded pending queue. Transient failures
// remain pending with a durable backoff; after the bounded attempt budget the
// row becomes failed for customer/operator visibility.
func (h *Handler) MaterializePendingJobs(ctx context.Context) error {
	if verifier, ok := h.store.(state.JobLegacyArtifactVerificationStore); ok {
		if err := h.verifyLegacyJobArtifacts(ctx, verifier); err != nil {
			return err
		}
	}
	images, ok := h.store.(state.JobImageMaterializationStore)
	if !ok {
		return fmt.Errorf("imaged: job image materialization store unavailable")
	}
	started := time.Now()
	var jobs []state.Job
	var err error
	owner := h.jobMaterializationClaimOwner()
	if claimer, ok := h.store.(state.JobImageMaterializationClaimer); ok {
		if _, ok := h.store.(state.JobImageMaterializationLeaseRenewer); !ok {
			return fmt.Errorf("imaged: job image materialization store cannot renew claim leases")
		}
		jobs, err = claimer.JobClaimPendingImageMaterialization(ctx, jobMaterializationBatchSize, owner, h.jobMaterializationLeaseTTL())
	} else {
		jobs, err = images.JobListPendingImageMaterialization(ctx, jobMaterializationBatchSize)
	}
	if h.ops != nil {
		h.ops.Observe("job_materialization_claim", time.Since(started), err)
	}
	if err != nil {
		return err
	}
	leaseContexts := make([]context.Context, len(jobs))
	stopRenewals := make([]func() error, len(jobs))
	if renewer, ok := h.store.(state.JobImageMaterializationLeaseRenewer); ok {
		for i, job := range jobs {
			leaseContexts[i], stopRenewals[i] = startJobMaterializationLeaseRenewal(ctx, renewer, job, owner, h.jobMaterializationLeaseTTL())
		}
	}
	for i, job := range jobs {
		var jobErr error
		if leaseContexts[i] != nil {
			//nolint:contextcheck // this derived context also cancels work when the claim is lost.
			jobErr = h.materializeClaimedJobWork(leaseContexts[i], images, job, owner)
		} else {
			jobErr = h.materializeClaimedJobWork(ctx, images, job, owner)
		}
		if stopRenewals[i] != nil {
			// Successful work already published under the live claim fence;
			// its released lease no longer requires a renewal acknowledgment.
			if renewalErr := stopRenewals[i](); renewalErr != nil && jobErr != nil {
				jobErr = errors.Join(jobErr, fmt.Errorf("imaged: job %s materialization lease renewal failed: %w", job.ID, renewalErr))
			}
		}
		if jobErr != nil {
			h.log.Warn("imaged: pending job image materialization failed", "job", job.ID, "err", jobErr)
		}
	}
	return nil
}

func (h *Handler) jobMaterializationLeaseTTL() time.Duration {
	if h.jobMaterializationLeaseOverride > 0 {
		return h.jobMaterializationLeaseOverride
	}
	return jobMaterializationLease
}

func startJobMaterializationLeaseRenewal(
	ctx context.Context,
	renewer state.JobImageMaterializationLeaseRenewer,
	job state.Job,
	owner string,
	lease time.Duration,
) (context.Context, func() error) {
	if lease <= 0 {
		lease = jobMaterializationLease
	}
	interval := lease / 3
	if interval <= 0 {
		interval = time.Nanosecond
	}
	workCtx, cancel := context.WithCancelCause(ctx)
	stopCh := make(chan struct{})
	done := make(chan error, 1)
	var mu sync.Mutex
	stopping := false
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				done <- nil
				return
			case <-ctx.Done():
				done <- nil
				return
			case <-ticker.C:
				renewCtx, renewCancel := context.WithTimeout(ctx, interval)
				err := renewer.JobRenewImageMaterializationLease(
					renewCtx, job.ID, job.ImageRef, owner, job.ImageMaterializationAttempts, lease)
				renewCancel()
				if err == nil {
					continue
				}
				mu.Lock()
				if stopping {
					mu.Unlock()
					done <- nil
					return
				}
				renewalErr := fmt.Errorf("renew lease for job %s: %w", job.ID, err)
				cancel(renewalErr)
				mu.Unlock()
				done <- renewalErr
				return
			}
		}
	}()
	stop := func() error {
		mu.Lock()
		stopping = true
		close(stopCh)
		mu.Unlock()
		err := <-done
		cancel(nil)
		return err
	}
	return workCtx, stop
}

// verifyLegacyJobArtifacts copies a readable legacy app layer into the
// job-owned key before releasing a pre-OCI job to the scheduler. App-layer GC
// can remove the old key after its deployment's rollback window, whereas the
// job key remains owned by the job. A failed probe or transfer is not proof of
// absence: retain the non-dispatchable state and retry later.
func (h *Handler) verifyLegacyJobArtifacts(ctx context.Context, verifier state.JobLegacyArtifactVerificationStore) error {
	jobs, err := verifier.JobClaimLegacyArtifactVerification(ctx, jobMaterializationBatchSize, h.jobMaterializationOwner(), jobMaterializationLease)
	if err != nil {
		return fmt.Errorf("imaged: claim legacy job artifacts: %w", err)
	}
	for _, job := range jobs {
		backend, backendErr := h.storageFor()
		if backendErr != nil {
			h.retryLegacyJobArtifact(ctx, verifier, job, fmt.Sprintf("storage backend: %v", backendErr))
			continue
		}
		found, supported, probeErr := storage.Exists(ctx, backend, job.ImageStorageKey)
		if probeErr != nil {
			h.retryLegacyJobArtifact(ctx, verifier, job, fmt.Sprintf("storage probe: %v", probeErr))
			continue
		}
		if !supported {
			h.retryLegacyJobArtifact(ctx, verifier, job, "storage backend does not support canonical existence checks")
			continue
		}
		if !found {
			h.finishMissingLegacyJobArtifact(ctx, verifier, job)
			continue
		}
		body, getErr := backend.Get(ctx, job.ImageStorageKey)
		if storage.IsNotFound(getErr) {
			h.finishMissingLegacyJobArtifact(ctx, verifier, job)
			continue
		}
		if getErr != nil {
			h.retryLegacyJobArtifact(ctx, verifier, job, fmt.Sprintf("read legacy artifact: %v", getErr))
			continue
		}
		jobKey := storagekey.JobLayer(job.ID)
		putErr := backend.Put(ctx, jobKey, body)
		closeErr := body.Close()
		if putErr != nil || closeErr != nil {
			h.retryLegacyJobArtifact(ctx, verifier, job, fmt.Sprintf("copy legacy artifact to job key: %v", errors.Join(putErr, closeErr)))
			continue
		}
		if _, err := verifier.JobFinishLegacyArtifactVerification(ctx, job.ID, job.ImageRef, h.jobMaterializationOwner(), jobKey, true, ""); err != nil {
			// A lease can expire or the source row can change after Put. Do not
			// delete the fixed job key here: a newer owner may have already
			// published that same key. A later claim safely retries the copy.
			h.log.Warn("imaged: finish legacy job artifact promotion", "job", job.ID, "err", err)
			continue
		}
		h.log.Info("imaged: promoted legacy job artifact", "job", job.ID, "key", jobKey)
	}
	return nil
}

func (h *Handler) finishMissingLegacyJobArtifact(ctx context.Context, verifier state.JobLegacyArtifactVerificationStore, job state.Job) {
	const reason = "legacy job artifact is missing from canonical storage"
	if _, err := verifier.JobFinishLegacyArtifactVerification(ctx, job.ID, job.ImageRef, h.jobMaterializationOwner(), "", false, reason); err != nil {
		h.log.Warn("imaged: finish missing legacy job artifact", "job", job.ID, "err", err)
		return
	}
	h.log.Warn("imaged: missing legacy job artifact", "job", job.ID)
}

func (h *Handler) retryLegacyJobArtifact(ctx context.Context, verifier state.JobLegacyArtifactVerificationStore, job state.Job, reason string) {
	if _, err := verifier.JobRetryLegacyArtifactVerification(ctx, job.ID, job.ImageRef, h.jobMaterializationOwner(), reason, time.Now().Add(jobMaterializationRetryDelay(job.ImageMaterializationAttempts))); err != nil {
		h.log.Warn("imaged: retry legacy job artifact verification", "job", job.ID, "reason", reason, "err", err)
		return
	}
	h.log.Warn("imaged: legacy job artifact verification deferred", "job", job.ID, "reason", reason)
}

func (h *Handler) failJobMaterialization(ctx context.Context, images state.JobImageMaterializationStore, job state.Job, owner, reason string) error {
	if claimer, ok := h.store.(state.JobImageMaterializationClaimer); ok {
		delay := jobMaterializationRetryDelay(job.ImageMaterializationAttempts)
		updated, err := claimer.JobRecordImageMaterializationFailure(ctx, job.ID, job.ImageRef, owner, reason, time.Now().Add(delay), jobMaterializationMaxAttempts)
		if err != nil {
			return fmt.Errorf("imaged: job %s materialization failed (%s), recording retry: %w", job.ID, reason, err)
		}
		if updated.ImageMaterializationStatus == "failed" {
			return fmt.Errorf("imaged: job %s materialization failed after %d attempts: %s", job.ID, updated.ImageMaterializationAttempts, reason)
		}
		return fmt.Errorf("imaged: job %s materialization attempt %d failed; retry scheduled: %s", job.ID, updated.ImageMaterializationAttempts, reason)
	}
	if _, err := images.JobSetImageMaterialization(ctx, job.ID, job.ImageRef, "failed", "", "", reason); err != nil {
		return fmt.Errorf("imaged: job %s materialization failed (%s), recording failure: %w", job.ID, reason, err)
	}
	return fmt.Errorf("imaged: job %s materialization failed: %s", job.ID, reason)
}

func (h *Handler) jobMaterializationOwner() string {
	if h.nodeName != "" {
		return h.nodeName
	}
	return "imaged"
}

func (h *Handler) jobMaterializationClaimOwner() string {
	return h.jobMaterializationOwner() + "/" + uuid.NewString()
}

func (h *Handler) cleanupJobMaterializationArtifact(ctx context.Context, be storage.StorageBackend, key string, mightBePublished bool) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var err error
	if mightBePublished {
		// A lost commit response can leave the image published and pinned.
		err = h.deleteJobArtifactKey(cleanupCtx, be, key)
	} else {
		err = be.Delete(cleanupCtx, key)
	}
	if err != nil && !storage.IsNotFound(err) {
		h.log.Warn("imaged: cleanup job materialization artifact", "key", key, "err", err)
	}
}

func jobMaterializationRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := jobMaterializationRetryBase
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= jobMaterializationRetryMax {
			return jobMaterializationRetryMax
		}
	}
	if delay > jobMaterializationRetryMax {
		return jobMaterializationRetryMax
	}
	return delay
}
