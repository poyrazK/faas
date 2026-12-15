package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// environmentJobInputPrefix returns a schedule's input_prefix, or nil.
func environmentJobInputPrefix(schedule *api.EnvironmentJobSchedule) *api.EnvironmentJobInputPrefix {
	if schedule == nil {
		return nil
	}
	return schedule.InputPrefix
}

// environmentJobPrefixOwner is the app owning an input_prefix's bucket: the
// named workload's app, or the scheduled workload's own.
func environmentJobPrefixOwner(in *api.EnvironmentJobInputPrefix, selfAppID string, resources []gitOpsIntentResource) (string, bool) {
	if in.Workload == "" {
		return selfAppID, selfAppID != ""
	}
	for _, resource := range resources {
		if resource.Resource == "workload/"+in.Workload && resource.AppID != "" {
			return resource.AppID, true
		}
	}
	return "", false
}

func environmentJobPrefixScope(in *api.EnvironmentJobInputPrefix) string {
	if in.Scope == "" {
		return api.DefaultEnvScope
	}
	return in.Scope
}

// environmentJobPrefixSpec is the stored spec an input_prefix resolves to.
// It matches what apid stores for the same fields, Incremental included.
func environmentJobPrefixSpec(in *api.EnvironmentJobInputPrefix, appID, bucketID string) JobPrefixSpec {
	perTask := in.PerTask
	if perTask == 0 {
		perTask = 1
	}
	spec := JobPrefixSpec{AppID: appID, BucketID: bucketID, Prefix: in.Prefix, Include: slices.Clone(in.Include),
		MinSize: in.MinSize, MaxSize: in.MaxSize, SkipIfExists: in.SkipIfExists, PerTask: perTask,
		OutputPrefix: in.OutputPrefix, Presign: in.Presign, Incremental: in.Incremental}
	if len(spec.Include) == 0 {
		spec.Include = nil
	}
	if in.ModifiedAfter != nil {
		t := in.ModifiedAfter.UTC()
		spec.ModifiedAfter = &t
	}
	return spec
}

// environmentJobPrefixSpecMatches reports whether a Job's stored prefix is
// the one its intent resolves to; bucketOwner, bucketScope and bucketName
// describe the stored spec's bucket.
func environmentJobPrefixSpecMatches(in *api.EnvironmentJobInputPrefix, ownerAppID string, stored *JobInputPrefix,
	bucketOwner, bucketScope, bucketName string) bool {
	if in == nil || stored == nil {
		return in == nil && stored == nil
	}
	if ownerAppID == "" || stored.Spec.AppID != ownerAppID || bucketOwner != ownerAppID ||
		bucketScope != environmentJobPrefixScope(in) || bucketName != in.Bucket || stored.Incremental != in.Incremental {
		return false
	}
	want := environmentJobPrefixSpec(in, ownerAppID, stored.Spec.BucketID)
	got := stored.Spec
	if len(got.Include) == 0 {
		got.Include = nil
	}
	return reflect.DeepEqual(want, got)
}

// storeEnvironmentGitOpsJobPrefixTx stores the managed Job's prefix when
// its bucket resolves and removes it otherwise; it reports whether a prefix
// is stored. An unresolved bucket isn't an error: a workload's bucket is
// often created by a deploy that follows this apply, and graph activation
// resolves it again (ADR-20261211103408 amendment 1).
func storeEnvironmentGitOpsJobPrefixTx(ctx context.Context, tx sqlc.DBTX, accountID, jobID, owner string, in *api.EnvironmentJobInputPrefix) (bool, error) {
	q := sqlc.New()
	clear := func() (bool, error) {
		_, err := q.JobInputPrefixDelete(ctx, tx, sqlc.JobInputPrefixDeleteParams{JobID: mustPgUUID(jobID), AccountID: mustPgUUID(accountID)})
		return false, mapErr(err)
	}
	if in == nil || !validUUID(owner) {
		return clear()
	}
	bucket, err := q.EnvironmentJobPrefixBucket(ctx, tx, sqlc.EnvironmentJobPrefixBucketParams{
		AppID: mustPgUUID(owner), Scope: environmentJobPrefixScope(in), Name: in.Bucket})
	if errors.Is(err, pgx.ErrNoRows) {
		return clear()
	}
	if err != nil {
		return false, mapErr(err)
	}
	if pgUUIDString(bucket.AccountID) != accountID || bucket.State != "ready" {
		return clear()
	}
	spec, err := json.Marshal(environmentJobPrefixSpec(in, owner, pgUUIDString(bucket.ID)))
	if err != nil {
		return false, ErrInvalidArgument
	}
	if err := q.JobInputPrefixUpsert(ctx, tx, sqlc.JobInputPrefixUpsertParams{
		JobID: mustPgUUID(jobID), AccountID: mustPgUUID(accountID), Spec: spec, Incremental: in.Incremental}); err != nil {
		return false, mapErr(err)
	}
	return true, nil
}

// syncEnvironmentGitOpsJobPrefixTx stores (or removes) the managed Job's
// prefix in the transaction that wrote the Job.
func syncEnvironmentGitOpsJobPrefixTx(ctx context.Context, tx pgx.Tx, accountID, jobID, selfAppID string,
	schedule *api.EnvironmentJobSchedule, resources []gitOpsIntentResource) error {
	in := environmentJobInputPrefix(schedule)
	owner := ""
	if in != nil {
		owner, _ = environmentJobPrefixOwner(in, selfAppID, resources)
	}
	_, err := storeEnvironmentGitOpsJobPrefixTx(ctx, tx, accountID, jobID, owner, in)
	return err
}

// storeEnvironmentGitOpsJobPrefixLocked is the in-memory store's form of
// storeEnvironmentGitOpsJobPrefixTx.
func (m *MemStore) storeEnvironmentGitOpsJobPrefixLocked(accountID, jobID, owner string, in *api.EnvironmentJobInputPrefix) bool {
	st := m.jobPrefixLocked()
	var bucket *ObjectBucket
	if in != nil && owner != "" {
		for _, b := range m.objectBuckets {
			if b.AppID == owner && b.Scope == environmentJobPrefixScope(in) && b.Name == in.Bucket && b.State != "deleted" {
				copy := b
				bucket = &copy
				break
			}
		}
	}
	if bucket == nil || bucket.AccountID != accountID || bucket.State != "ready" {
		delete(st.prefixes, jobID)
		return false
	}
	next := JobInputPrefix{JobID: jobID, AccountID: accountID, Spec: environmentJobPrefixSpec(in, owner, bucket.ID), Incremental: in.Incremental}
	if existing, ok := st.prefixes[jobID]; ok {
		next.CheckpointResetAt = existing.CheckpointResetAt
		if !reflect.DeepEqual(existing.Spec, next.Spec) {
			now := time.Now().UTC()
			next.CheckpointResetAt = &now
		}
	}
	st.prefixes[jobID] = next
	return true
}

// syncEnvironmentGitOpsJobPrefixLocked is the in-memory store's form.
func (m *MemStore) syncEnvironmentGitOpsJobPrefixLocked(accountID, jobID, selfAppID string,
	schedule *api.EnvironmentJobSchedule, resources []gitOpsIntentResource) error {
	in := environmentJobInputPrefix(schedule)
	owner := ""
	if in != nil {
		owner, _ = environmentJobPrefixOwner(in, selfAppID, resources)
	}
	m.storeEnvironmentGitOpsJobPrefixLocked(accountID, jobID, owner, in)
	return nil
}

// environmentGitOpsJobPrefixOwner is the app owning a graph member's
// input_prefix bucket.
func environmentGitOpsJobPrefixOwner(graph EnvironmentWorkloadGraph, member EnvironmentWorkloadGraphMember, in *api.EnvironmentJobInputPrefix) string {
	if in.Workload == "" {
		return member.AppID
	}
	return graph.ResourceIDs["workload/"+in.Workload]
}

// environmentGitOpsJobPrefixReadyTx reports whether a managed Job stores the
// prefix its intent resolves to (none when the intent names none).
func environmentGitOpsJobPrefixReadyTx(ctx context.Context, tx sqlc.DBTX, graph EnvironmentWorkloadGraph,
	member EnvironmentWorkloadGraphMember, intent EnvironmentWorkloadIntent) (bool, error) {
	in := environmentJobInputPrefix(intent.Schedule)
	row, err := sqlc.New().EnvironmentJobPrefixStored(ctx, tx, mustPgUUID(member.JobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return in == nil, nil
	}
	if err != nil {
		return false, mapErr(err)
	}
	if in == nil {
		return false, nil
	}
	stored := JobInputPrefix{Incremental: row.Incremental}
	if err := json.Unmarshal(row.Spec, &stored.Spec); err != nil {
		return false, fmt.Errorf("decode stored job prefix spec: %w", err)
	}
	return environmentJobPrefixSpecMatches(in, environmentGitOpsJobPrefixOwner(graph, member, in), &stored,
		pgUUIDStringOrEmpty(row.BucketAppID), row.BucketScope.String, row.BucketName.String), nil
}

// environmentGitOpsJobPrefixReadyLocked is the in-memory store's form.
func (m *MemStore) environmentGitOpsJobPrefixReadyLocked(graph EnvironmentWorkloadGraph, member EnvironmentWorkloadGraphMember,
	intent EnvironmentWorkloadIntent) bool {
	in := environmentJobInputPrefix(intent.Schedule)
	stored, ok := m.jobPrefixLocked().prefixes[member.JobID]
	if !ok {
		return in == nil
	}
	if in == nil {
		return false
	}
	bucket := m.objectBuckets[stored.Spec.BucketID]
	return environmentJobPrefixSpecMatches(in, environmentGitOpsJobPrefixOwner(graph, member, in), &stored,
		bucket.AppID, bucket.Scope, bucket.Name)
}

// EnvironmentGitOpsPrefixRun reports whether run is the listed prefix run
// of a GitOps Job's current stored prefix: the only run with more than one
// task or with inputs that a prefix schedule may dispatch or prove serving
// with (ADR-20261211103408 amendment 1).
func EnvironmentGitOpsPrefixRun(intent EnvironmentWorkloadIntent, job Job, run JobRun, stored JobInputPrefix, listing JobPrefixListing) bool {
	return environmentJobInputPrefix(intent.Schedule) != nil && stored.JobID == job.ID && listing.RunID == run.ID &&
		listing.JobID == job.ID && run.JobID == job.ID && listing.Status == JobPrefixListingListed &&
		run.Tasks >= 1 && run.InputManifestURI == "" && run.InputManifestSHA256 == "" &&
		reflect.DeepEqual(listing.Spec, stored.Spec)
}

// environmentGitOpsPrefixRunLocked is EnvironmentGitOpsPrefixRun over the
// in-memory store's rows.
func (m *MemStore) environmentGitOpsPrefixRunLocked(intent EnvironmentWorkloadIntent, job Job, run JobRun) bool {
	st := m.jobPrefixLocked()
	stored, ok := st.prefixes[job.ID]
	listing, listed := st.listings[run.ID]
	return ok && listed && EnvironmentGitOpsPrefixRun(intent, job, run, stored, listing)
}

// bindEnvironmentGitOpsJobPrefixTx resolves a graph member's input_prefix
// again when the graph activates, once its workloads have deployed.
func bindEnvironmentGitOpsJobPrefixTx(ctx context.Context, tx sqlc.DBTX, graph EnvironmentWorkloadGraph,
	member EnvironmentWorkloadGraphMember, intent EnvironmentWorkloadIntent) error {
	in := environmentJobInputPrefix(intent.Schedule)
	if in == nil {
		return nil
	}
	_, err := storeEnvironmentGitOpsJobPrefixTx(ctx, tx, intent.AccountID, member.JobID, environmentGitOpsJobPrefixOwner(graph, member, in), in)
	return err
}

// bindEnvironmentGitOpsJobPrefixLocked is the in-memory store's form.
func (m *MemStore) bindEnvironmentGitOpsJobPrefixLocked(graph EnvironmentWorkloadGraph, member EnvironmentWorkloadGraphMember,
	intent EnvironmentWorkloadIntent) {
	if in := environmentJobInputPrefix(intent.Schedule); in != nil {
		m.storeEnvironmentGitOpsJobPrefixLocked(intent.AccountID, member.JobID, environmentGitOpsJobPrefixOwner(graph, member, in), in)
	}
}
