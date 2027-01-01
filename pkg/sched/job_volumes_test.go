package sched_test

// adr: 20261228093500 §4 — a job starts where its volumes are, and one that
// writes succeeds only once its output is the volume's newest version.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// jobVolumesFake is the volume store and the vmmd side of one run.
type jobVolumesFake struct {
	*sched.FakeVMM
	vols       []agentstore.JobRunVolume
	takeErr    error
	prepareErr error
	publishErr []error // one per try, then nil
	held       bool    // whether the attempt still has the task
	full       bool    // no volume disk for what the run writes
	bootErr    error

	mu         sync.Mutex
	events     []string
	boot       sched.JobVmmSpec
	prepared   []agentstore.DeploymentVolume
	roomGB     int
	published  sched.JobVolumePublishSpec
	output     json.RawMessage
	publishing []agentstore.PublishingJobAttempt
}

func (f *jobVolumesFake) event(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, name)
}

func (f *jobVolumesFake) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

func (f *jobVolumesFake) JobRunVolumes(context.Context, string) ([]agentstore.JobRunVolume, error) {
	return f.vols, nil
}

func (f *jobVolumesFake) TakeJobVolumeWriter(context.Context, string, string) (string, error) {
	return "newest", f.takeErr
}

func (f *jobVolumesFake) BeginJobVolumePublish(_ context.Context, a agentstore.JobAttempt, output json.RawMessage, _ time.Duration) (agentstore.JobVolumePublication, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(output) > 0 {
		f.output = output
	}
	return agentstore.JobVolumePublication{AccountID: "account", VolumeID: "out", OutputManifest: f.output}, nil
}

func (f *jobVolumesFake) RecordJobVolumeVersion(context.Context, agentstore.JobAttempt, agentstore.JobVolumeVersion) (bool, error) {
	f.event("record")
	return f.held, nil
}

func (f *jobVolumesFake) PublishingJobAttempts(context.Context, int) ([]agentstore.PublishingJobAttempt, error) {
	return f.publishing, nil
}

func (f *jobVolumesFake) PrepareAppVolumes(_ context.Context, _, _ string, vols []agentstore.DeploymentVolume) error {
	f.prepared = vols
	return f.prepareErr
}

func (f *jobVolumesFake) SandboxVolumeRoom(_ context.Context, _ string, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error) {
	f.roomGB = int(req.GetVolumeGb())
	return &vmmdpb.SandboxVolumeRoomResponse{Fits: !f.full}, nil
}

func (f *jobVolumesFake) Destroy(ctx context.Context, node, instance string) error {
	f.event("stop")
	return f.FakeVMM.Destroy(ctx, node, instance)
}

func (f *jobVolumesFake) JobColdBoot(_ context.Context, spec sched.JobVmmSpec) (sched.JobVmmResult, error) {
	f.boot = spec
	if f.bootErr != nil {
		return sched.JobVmmResult{}, f.bootErr
	}
	return sched.JobVmmResult{InstanceID: spec.InstanceID, NodeID: spec.NodeID, Netns: "fc-job-vol", HostIP: "10.100.0.29", GuestUID: 20029}, nil
}

func (f *jobVolumesFake) PublishJobVolume(_ context.Context, spec sched.JobVolumePublishSpec) (agentstore.JobVolumeVersion, error) {
	f.event("publish")
	f.published = spec
	if len(f.publishErr) > 0 {
		err := f.publishErr[0]
		f.publishErr = f.publishErr[1:]
		return agentstore.JobVolumeVersion{}, err
	}
	return agentstore.JobVolumeVersion{SizeBytes: 1}, nil
}

func (f *jobVolumesFake) DropJobVolume(context.Context, string, string, string) error {
	f.event("drop")
	return nil
}

func jobVolumesEngine(t *testing.T, store state.Store, f *jobVolumesFake) *sched.Engine {
	t.Helper()
	return sched.XNewEngine(t, store, f, &sched.FakeNotifier{}, "1.10.0").
		WithJobLeaser(sched.AdaptJobLeaser(sched.NewMemLeaser(nil))).WithJobVmmClient(f).WithJobVolumes(f)
}

var jobReadsAndWrites = []agentstore.JobRunVolume{
	{VolumeID: "data", Name: "data", Mode: agentstore.SandboxVolumeRO, MountPath: "/data", VersionID: "v1", Stored: true, SizeGB: 4},
	{VolumeID: "out", Name: "out", Mode: agentstore.SandboxVolumeRW, MountPath: "/out", SizeGB: 8},
}

func TestWakeJobAttachesItsVolumes(t *testing.T) {
	store := state.NewMemStore()
	acct, _, run := sched.SeedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
	f := &jobVolumesFake{FakeVMM: &sched.FakeVMM{}, vols: jobReadsAndWrites}
	if _, err := jobVolumesEngine(t, store, f).WakeJob(t.Context(), acct.ID, run.ID, 0); err != nil {
		t.Fatal(err)
	}
	want := []sched.JobVmmVolume{{VolumeID: "data", VersionID: "v1", MountPath: "/data", SizeGB: 4},
		{VolumeID: "out", VersionID: "newest", MountPath: "/out", Write: true, SizeGB: 8}}
	if !slices.Equal(f.boot.Volumes, want) {
		t.Fatalf("booted with %+v", f.boot.Volumes)
	}
	// The written volume's base is copied to the node too.
	if len(f.prepared) != 2 || f.prepared[1].VersionID != "newest" {
		t.Fatalf("prepared %+v", f.prepared)
	}
	if f.roomGB != 8 {
		t.Fatalf("asked for %d GB of room, want the written copy's 8", f.roomGB)
	}
}

// A task whose volumes are not ready takes no instance and stays queued.
func TestJobWaitsForItsVolumes(t *testing.T) {
	for _, tc := range []struct {
		name                string
		takeErr, prepareErr error
		gone, full          bool
		want                error
		status, reason      string
	}{
		{name: "writer elsewhere", takeErr: agentstore.ErrNamedVolumeInUse, want: sched.ErrJobVolumeBusy, status: "queued"},
		{name: "being copied", prepareErr: context.DeadlineExceeded, want: sched.ErrJobVolumesPreparing, status: "queued"},
		{name: "no room", prepareErr: sched.ErrAppVolumesNoRoom, want: sched.ErrJobVolumesNotPlaced, status: "queued"},
		{name: "no room to write", full: true, want: sched.ErrJobVolumesNotPlaced, status: "queued"},
		{name: "old vmmd", prepareErr: sched.ErrAppVolumesUnsupported, want: sched.ErrJobVolumesNotPlaced, status: "queued"},
		{name: "version deleted", gone: true, status: "failed", reason: "version this run reads was deleted"},
		{name: "written volume deleted", takeErr: agentstore.ErrNamedVolumeNotFound, status: "failed", reason: "volume this run writes was deleted"},
		{name: "unsaved writes", takeErr: agentstore.ErrNamedVolumeUnsaved, status: "failed", reason: "not stored in a version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			acct, _, run := sched.SeedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
			f := &jobVolumesFake{FakeVMM: &sched.FakeVMM{}, vols: slices.Clone(jobReadsAndWrites), takeErr: tc.takeErr, prepareErr: tc.prepareErr, full: tc.full}
			f.vols[0].Stored = !tc.gone
			e := jobVolumesEngine(t, store, f)
			if _, err := e.WakeJob(t.Context(), acct.ID, run.ID, 0); err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if err := e.DispatchJobsTick(t.Context()); err != nil {
				t.Fatal(err)
			}
			task, err := store.JobTaskGet(t.Context(), run.ID, 0)
			if err != nil || task.Status != tc.status || task.InstanceID != nil || f.boot.InstanceID != "" {
				t.Fatalf("task %+v, %v; booted %q", task, err, f.boot.InstanceID)
			}
			if tc.reason != "" && (task.ErrorMessage == nil || !strings.Contains(*task.ErrorMessage, tc.reason)) {
				t.Fatalf("the customer reads %v, want %q", task.ErrorMessage, tc.reason)
			}
			if tc.status == "queued" && (task.NextAttemptAt == nil || !task.NextAttemptAt.After(time.Now())) {
				t.Fatalf("the task is tried again at %v", task.NextAttemptAt)
			}
		})
	}
}

// A node that filled up after it was asked is no failure of the job: the task
// waits with all its tries, and does not go straight back to that node.
func TestJobOfAFullNodeKeepsItsTries(t *testing.T) {
	store := state.NewMemStore()
	acct, job, _ := sched.SeedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
	zero := 0
	run, _, err := store.JobRunCreate(t.Context(), job.ID, acct.ID, "manual", nil, &zero, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	f := &jobVolumesFake{FakeVMM: &sched.FakeVMM{}, vols: jobReadsAndWrites,
		bootErr: api.NewProblem(503, api.CodeCapacity, api.NodeVolumeDiskFullTitle, "full")}
	e := jobVolumesEngine(t, store, f)
	before, err := store.JobTaskGet(t.Context(), run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.WakeJob(t.Context(), acct.ID, run.ID, 0); !errors.Is(err, sched.ErrJobVolumesNotPlaced) {
		t.Fatalf("a full node: %v", err)
	}
	task, err := store.JobTaskGet(t.Context(), run.ID, 0)
	if err != nil || task.Status != "queued" || task.InstanceID != nil || task.Attempt != before.Attempt ||
		task.NextAttemptAt == nil || !task.NextAttemptAt.After(time.Now()) {
		t.Fatalf("task %+v, %v; want it queued at attempt %d", task, err, before.Attempt)
	}

	// The only node is left out once, then tried again.
	f.bootErr = nil
	for i, want := range []error{sched.ErrJobVolumesNotPlaced, nil} {
		if err := store.JobTaskRequeue(t.Context(), run.ID, 0, time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.WakeJob(t.Context(), acct.ID, run.ID, 0); !errors.Is(err, want) {
			t.Fatalf("try %d: %v, want %v", i, err, want)
		}
	}
}

// Nobody publishes what a cancelled attempt wrote, so its disk is freed.
func TestCancelledJobDropsItsVolumeCopy(t *testing.T) {
	store := state.NewMemStore()
	acct, _, run := sched.SeedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
	f := &jobVolumesFake{FakeVMM: &sched.FakeVMM{}, vols: jobReadsAndWrites}
	e := jobVolumesEngine(t, store, f)
	if _, err := e.WakeJob(t.Context(), acct.ID, run.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.JobTaskCancel(t.Context(), run.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.ReconcileCancelledJobRun(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.seen(), "drop") {
		t.Fatalf("the copy stays: %v", f.seen())
	}
}

func TestJobVolumeIsStoredBeforeTheTaskSucceeds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		exitCode   int
		class      string
		publishErr []error
		lost       bool // the run was cancelled meanwhile
		status     string
		events     string
	}{
		{name: "succeeds", class: "succeeded", status: "succeeded", events: "stop publish record"},
		{name: "fails", exitCode: 1, class: "failed", status: "failed", events: "stop drop"},
		{name: "copy lost", class: "succeeded", publishErr: []error{sched.ErrJobVolumeLost}, status: "failed", events: "stop publish drop"},
		{name: "attempt over", class: "succeeded", lost: true, status: "claimed", events: "stop publish record drop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			acct, job, _ := sched.SeedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
			zero := 0
			run, _, err := store.JobRunCreate(t.Context(), job.ID, acct.ID, "manual", nil, &zero, nil, nil, 1)
			if err != nil {
				t.Fatal(err)
			}
			f := &jobVolumesFake{FakeVMM: &sched.FakeVMM{}, vols: jobReadsAndWrites, publishErr: tc.publishErr, held: !tc.lost}
			e := jobVolumesEngine(t, store, f)
			woke, err := e.WakeJob(t.Context(), acct.ID, run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.HandleJobExit(t.Context(), acct.ID, run.ID, 0, tc.exitCode, tc.class, string(woke.LeaseToken)); err != nil {
				t.Fatal(err)
			}
			task, err := store.JobTaskGet(t.Context(), run.ID, 0)
			if err != nil || task.Status != tc.status {
				t.Fatalf("task = %+v, %v; want %s", task, err, tc.status)
			}
			if got := strings.Join(f.seen(), " "); got != tc.events {
				t.Fatalf("events %q, want %q", got, tc.events)
			}
			if tc.publishErr != nil && (task.ErrorMessage == nil || !strings.HasPrefix(*task.ErrorMessage, api.CodeVolumePublishFailed)) {
				t.Fatalf("message = %v", task.ErrorMessage)
			}
			if ins, err := store.InstanceByID(t.Context(), woke.InstanceID); err != nil || ins.State != string(state.StateStopped) {
				t.Fatalf("instance = %+v, %v", ins, err)
			}
		})
	}
}

// A scheduler that restarts while a volume is being stored finishes the task,
// whose VM is gone.
func TestResumeJobVolumePublishes(t *testing.T) {
	store := state.NewMemStore()
	acct, _, run := sched.SeedJobRun(t, store, json.RawMessage(`{}`), json.RawMessage(`{}`))
	f := &jobVolumesFake{FakeVMM: &sched.FakeVMM{}, vols: jobReadsAndWrites, held: true, output: json.RawMessage(`{"version":1,"artifacts":[]}`)}
	woke, err := jobVolumesEngine(t, store, f).WakeJob(t.Context(), acct.ID, run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.publishing = []agentstore.PublishingJobAttempt{{JobAttempt: agentstore.JobAttempt{RunID: run.ID, InstanceID: woke.InstanceID,
		LeaseToken: string(woke.LeaseToken)}, AccountID: acct.ID}}
	next := jobVolumesEngine(t, store, f)
	if n, err := next.ResumeJobVolumePublishes(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("resumed %d, %v", n, err)
	}
	waitJobTaskSettled(t, store, run.ID)
	task, err := store.JobTaskGet(t.Context(), run.ID, 0)
	if err != nil || string(task.OutputManifest) != string(f.output) || f.published.InstanceID != woke.InstanceID {
		t.Fatalf("task = %+v, published %+v", task, f.published)
	}
}
