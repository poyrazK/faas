package sched

import (
	"context"
	"errors"
	"math"
	"sync"

	"github.com/onebox-faas/faas/pkg/apptaskproto"
	"github.com/onebox-faas/faas/pkg/dataapiinspectioncommand"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/rehearsalcommand"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ResolvedAppTaskRuntime is the command-free result of resolving a task's
// immutable deployment pin into one vmmd wake envelope.
type ResolvedAppTaskRuntime struct {
	NodeID          string
	RuntimeID       string
	Spec            AppTaskRestoreSpec
	releaseBindings state.ReleasePostgresBindings
	release         func()
	ready           func(context.Context) error
	publish         func(context.Context, *AppTaskRestoreOutcome) error
	// retire ends the task VM's service-mesh identity before the VM is
	// destroyed (ADR-20261118070000). Nil when the task has none.
	retire func(context.Context) error
}

type AppTaskRuntimeResolver func(context.Context, AppTaskRestoreRequest) (ResolvedAppTaskRuntime, error)

// RoutedAppTaskVMM is the scheduler-side production transport. Restore and
// Execute are separate methods so command bytes cannot accidentally enter the
// preparation request.
type RoutedAppTaskVMM interface {
	RestoreAppTask(context.Context, string, AppTaskRestoreSpec) (*AppTaskRestoreOutcome, error)
	ExecuteAppTask(context.Context, string, string, apptaskproto.Request) (apptaskproto.Result, error)
	Destroy(context.Context, string, string) error
}

type RoutedVmmdAppTaskBackend struct {
	router  RoutedAppTaskVMM
	resolve AppTaskRuntimeResolver
}

func NewRoutedVmmdAppTaskBackend(router RoutedAppTaskVMM, resolve AppTaskRuntimeResolver) *RoutedVmmdAppTaskBackend {
	return &RoutedVmmdAppTaskBackend{router: router, resolve: resolve}
}

func (b *RoutedVmmdAppTaskBackend) Restore(ctx context.Context, request AppTaskRestoreRequest) (AppTaskSession, error) {
	fields, _ := wire.FromContext(ctx)
	fields.AppID = request.AppID
	fields.WakeID = request.LeaseToken
	ctx = wire.WithContext(ctx, fields)
	if b == nil || b.router == nil || b.resolve == nil {
		return nil, ErrAppTaskCoordinatorNotWired
	}
	resolved, err := b.resolve(ctx, request)
	if err != nil {
		return nil, withAppTaskStage("resolve", err)
	}
	runtimeID := request.ID
	if resolved.RuntimeID != "" {
		runtimeID = resolved.RuntimeID
	}
	if resolved.NodeID == "" || resolved.Spec.Instance != runtimeID || resolved.Spec.DeploymentID != request.DeploymentID {
		if resolved.release != nil {
			resolved.release()
		}
		return nil, errors.New("sched: app task resolver returned an invalid runtime identity")
	}
	outcome, err := b.router.RestoreAppTask(ctx, resolved.NodeID, resolved.Spec)
	if err != nil {
		cleanupErr := destroyRestoredAppTask(ctx, b.router, resolved.NodeID, runtimeID)
		if cleanupErr == nil && resolved.release != nil {
			resolved.release()
		}
		if cleanupErr != nil {
			return nil, withAppTaskStage("vmmd_restore", errors.Join(err, cleanupErr))
		}
		return nil, withAppTaskStage("vmmd_restore", err)
	}
	if outcome == nil || outcome.Instance == "" || outcome.Instance != runtimeID {
		cleanupErr := destroyRestoredAppTask(ctx, b.router, resolved.NodeID, runtimeID)
		identityErr := errors.New("sched: vmmd returned an unexpected app task instance")
		if cleanupErr != nil {
			return nil, errors.Join(identityErr, cleanupErr)
		}
		if resolved.release != nil {
			resolved.release()
		}
		return nil, identityErr
	}
	if resolved.ready != nil {
		if err := resolved.ready(ctx); err != nil {
			cleanupErr := destroyRestoredAppTask(ctx, b.router, resolved.NodeID, request.ID)
			if cleanupErr == nil && resolved.release != nil {
				resolved.release()
			}
			return nil, errors.Join(err, cleanupErr)
		}
	}
	if resolved.Spec.App.RehearsalRunID != "" || resolved.publish != nil {
		var publishErr error
		if resolved.publish == nil {
			publishErr = errors.New("contained command network publisher unavailable")
		} else {
			publishErr = withAppTaskStage("network_identity", resolved.publish(ctx, outcome))
		}
		if publishErr != nil {
			cleanupErr := destroyRestoredAppTask(ctx, b.router, resolved.NodeID, request.ID)
			if cleanupErr == nil && resolved.release != nil {
				resolved.release()
			}
			return nil, errors.Join(publishErr, cleanupErr)
		}
	}
	return &routedVmmdAppTaskSession{
		router: b.router, nodeID: resolved.NodeID, instance: outcome.Instance, release: resolved.release, retire: resolved.retire,
		releaseBindings: resolved.releaseBindings,
	}, nil
}

func destroyRestoredAppTask(parent context.Context, router RoutedAppTaskVMM, nodeID, instance string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), defaultAppTaskDestroyTimeout)
	defer cancel()
	return router.Destroy(cleanupCtx, nodeID, instance)
}

type routedVmmdAppTaskSession struct {
	router          RoutedAppTaskVMM
	nodeID          string
	instance        string
	release         func()
	retire          func(context.Context) error
	once            sync.Once
	releaseBindings state.ReleasePostgresBindings
}

func (s *routedVmmdAppTaskSession) releasePostgresBindings() state.ReleasePostgresBindings {
	return s.releaseBindings
}

func (s *routedVmmdAppTaskSession) Execute(ctx context.Context, request AppTaskExecuteRequest) (AppTaskOutcome, error) {
	timeoutSeconds := int(math.Ceil(request.Timeout.Seconds()))
	wireReq := apptaskproto.Request{
		Version: apptaskproto.Version, TaskID: s.instance,
		Command: append([]string(nil), request.Command...), CommandShell: request.CommandShell,
		TimeoutSeconds: timeoutSeconds, MaxOutputBytes: request.MaxOutputBytes,
	}
	if rehearsalcommand.IsCommand(wireReq.Command) {
		wireReq.Version = apptaskproto.RehearsalVersion
	}
	if dataapiinspectioncommand.IsCommand(wireReq.Command) {
		wireReq.Version = apptaskproto.DataAPIInspectionVersion
	}
	if objectreadprobe.IsCommand(wireReq.Command) {
		wireReq.Version = apptaskproto.ObjectStorageReadVersion
	}
	if err := wireReq.Validate(); err != nil {
		return AppTaskOutcome{}, err
	}
	var result apptaskproto.Result
	var err error
	if request.Interactive != nil {
		interactive, ok := s.router.(interface {
			ExecuteInteractiveAppTask(context.Context, string, string, apptaskproto.Request, AppTaskAttachSpec) (apptaskproto.Result, error)
		})
		if !ok {
			return AppTaskOutcome{}, errors.New("sched: app task router does not support interactive sessions")
		}
		result, err = interactive.ExecuteInteractiveAppTask(ctx, s.nodeID, s.instance, wireReq, *request.Interactive)
	} else if streaming, ok := s.router.(interface {
		ExecuteAppTaskWithOutput(context.Context, string, string, apptaskproto.Request, apptaskproto.OutputReceiver) (apptaskproto.Result, error)
	}); ok {
		result, err = streaming.ExecuteAppTaskWithOutput(ctx, s.nodeID, s.instance, wireReq, nil)
	} else {
		result, err = s.router.ExecuteAppTask(ctx, s.nodeID, s.instance, wireReq)
	}
	if err != nil {
		return AppTaskOutcome{}, err
	}
	outcome := appTaskOutcomeFromProtocol(result)
	if wireReq.Version == apptaskproto.DataAPIInspectionVersion && result.Status == apptaskproto.StatusSucceeded && result.ExitCode != nil && *result.ExitCode == 0 && !result.OutputTruncated {
		outcome.DataAPIInspectionProtocol = wireReq.Version
	}
	return outcome, nil
}

// NodeID names the compute node whose vmmd owns the task VM.
func (s *routedVmmdAppTaskSession) NodeID() string { return s.nodeID }

func (s *routedVmmdAppTaskSession) Destroy(ctx context.Context) error {
	// Retire the mesh identity first so a host address vmmd frees never
	// names this app. Best effort: the caller lookup also requires the task
	// to be running under its lease, which finalizing the task ends.
	if s.retire != nil {
		_ = s.retire(ctx)
	}
	if err := s.router.Destroy(ctx, s.nodeID, s.instance); err != nil {
		return err
	}
	s.once.Do(func() {
		if s.release != nil {
			s.release()
		}
	})
	return nil
}

func appTaskOutcomeFromProtocol(result apptaskproto.Result) AppTaskOutcome {
	status := state.AppTaskFailed
	switch result.Status {
	case apptaskproto.StatusSucceeded:
		status = state.AppTaskSucceeded
	case apptaskproto.StatusTimedOut:
		status = state.AppTaskTimedOut
	}
	return AppTaskOutcome{
		Status: status, StdoutTail: string(result.Stdout), StderrTail: string(result.Stderr),
		OutputTruncated: result.OutputTruncated, ExitCode: result.ExitCode,
		OutcomeCode: result.OutcomeCode,
		FailureCode: result.FailureCode, FailureMessage: result.FailureMessage,
	}
}

func (b *RoutedVmmdAppTaskBackend) QuiescePromotionMigration(ctx context.Context, job state.PromotionMigrationQuiescenceJob) error {
	if b == nil || b.router == nil || job.NodeID == "" || job.InstanceID == "" {
		return ErrAppTaskCoordinatorNotWired
	}
	return b.router.Destroy(ctx, job.NodeID, job.InstanceID)
}
