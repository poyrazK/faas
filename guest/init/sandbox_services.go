package main

import (
	"context"
	"crypto/sha256"
	"reflect"
	"slices"
	"sort"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// namedService lives in the session's command table. Its definition contains
// only explicit overrides. Each launch resolves the current session env.
// All fields are protected by sandboxCommands.mu.
type namedService struct {
	spec     sandboxproto.Request
	view     api.SandboxService
	changing bool
	deadline time.Time
	restarts []time.Time
	next     time.Time
	timer    *time.Timer
	edit     *serviceEditTimer
	// A shared restart or a manual action cannot authorize a later undo.
	invalidRollbackID string
	healthCancel      context.CancelFunc
	healthStopping    chan struct{}
	healthRestart     bool
}

func (v *namedService) snapshotLocked(c *sandboxCommands) api.SandboxService {
	cmd := c.byID[v.view.Handle]
	if cmd == nil || v.view.ExitCode != nil {
		return v.view
	}
	select {
	case <-cmd.exited:
		v.cancelEditLocked(c)
		v.finishEditProbeLocked(cmd.handle, "failed")
		code := cmd.exit.code
		v.view.ExitCode, v.view.Signal, v.view.TimedOut = &code, cmd.exit.signal, cmd.timedOut
		v.view.SandboxCommandTermination = cmd.exit.report(cmd.timedOut)
		switch {
		case v.view.State == "stopping" && !v.healthRestart:
			v.view.State = "stopped"
		case code != 0 || cmd.timedOut:
			v.view.State = "failed"
		default:
			v.view.State = "exited"
		}
		if !v.changing && !c.restartsClosed && !c.stack.shuttingDown(v.view.Name) && v.view.State != "stopped" {
			v.planRestartLocked(c.now())
			if v.view.State == "restarting" {
				c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestarting, Attempt: v.view.RestartCount + 1})
			} else if v.view.RestartBlockedReason != "" {
				c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestartBlocked, Reason: v.view.RestartBlockedReason})
			}
		}
	default:
	}
	return v.view
}

func (s *sandboxServer) service(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	if req.Op == sandboxproto.OpServiceStart {
		health, policy, prob := api.NormalizeSandboxServicePolicies(req.Ready, req.HealthCheck, req.RestartPolicy, req.RestartOnEdit...)
		if prob != nil {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%s", prob.Detail)
		}
		req.HealthCheck, req.RestartPolicy = health, policy
		req.RestartOnEdit = slices.Sorted(slices.Values(req.RestartOnEdit))
	}
	c := s.commands
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.Op == sandboxproto.OpServiceList {
		list := api.SandboxServiceList{Items: make([]api.SandboxService, 0, len(c.services))}
		for _, v := range c.services {
			list.Items = append(list.Items, v.snapshotLocked(c))
		}
		sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Name < list.Items[j].Name })
		return list, nil
	}
	name := req.ServiceName
	v := c.services[name]
	if c.stack.owns(name) && req.Op != sandboxproto.OpServiceGet &&
		(v == nil || c.stack.shuttingDown(name) || req.Op == sandboxproto.OpServiceDelete) {
		return nil, sandboxError(sandboxproto.CodeCommandConflict, "service %s belongs to the session stack", name)
	}
	if v == nil {
		if req.Op != sandboxproto.OpServiceStart {
			return nil, sandboxError(sandboxproto.CodeNotFound, "no service named %s", name)
		}
		if c.definitionCountLocked() >= c.max {
			return nil, sandboxError(sandboxproto.CodeLimit, "remove a service before defining another (limit %d)", c.max)
		}
		v = &namedService{spec: req}
		return s.launchServiceLocked(ctx, v, call, false)
	}
	view := v.snapshotLocked(c)
	if req.Op == sandboxproto.OpServiceGet {
		return view, nil
	}
	if v.changing {
		return nil, sandboxError(sandboxproto.CodeCommandConflict, "service %s is changing", name)
	}
	if req.Op == sandboxproto.OpServiceStart {
		if !reflect.DeepEqual(v.spec, req) {
			return nil, sandboxError(sandboxproto.CodeCommandConflict, "service %s already has a different definition", name)
		}
		// PUT is safe even when the original command has already exited.
		// Recheck a timed-out startup without starting another process.
		if view.State == "unready" {
			return s.probeServiceLocked(ctx, v, c.byID[view.Handle], call)
		}
		return view, nil
	}
	return s.changeServiceLocked(ctx, req, v, view, call)
}

func (s *sandboxServer) changeServiceLocked(ctx context.Context, req sandboxproto.Request, v *namedService, view api.SandboxService, call *sandboxproto.Call) (any, error) {
	c := s.commands
	// Stopping during restart backoff changes the dependency outcome
	// without another process exit to wake waiting stack members.
	defer c.stack.notifyLocked()
	name := req.ServiceName
	// Recheck today's caps before disrupting a service restored from a
	// checkpoint or started under a different plan.
	if req.Op == sandboxproto.OpServiceRestart && (v.spec.TimeoutMillis > req.TimeoutMillis || v.spec.MaxOutputBytes > req.MaxOutputBytes) {
		return nil, sandboxError(sandboxproto.CodeCommandConflict, "service %s exceeds the current command limits", name)
	}
	// Cancel under the same lock as automatic admission. Even after log
	// eviction a pending restart still belongs to this definition.
	if h := v.view.EditRestartHistory; len(h) > 0 {
		v.invalidRollbackID = h[len(h)-1].RestartID
	}
	v.cancelEditLocked(c)
	v.stopHealthLocked()
	v.healthRestart = false
	if view.State == "restarting" {
		v.cancelRestartLocked()
		view = v.view
	}
	// A manual action owns the next launch. Let a health-triggered stop
	// finish signaling the old group before touching it or starting a new one.
	if stopped := v.healthStopping; stopped != nil {
		v.changing = true
		c.mu.Unlock()
		<-stopped
		c.mu.Lock()
		v.changing = false
		view = v.snapshotLocked(c)
	}
	if cmd := c.byID[view.Handle]; cmd != nil {
		v.changing = true
		if view.ExitCode == nil {
			v.view.State = "stopping"
		}
		c.mu.Unlock()
		err := stopServiceCommand(cmd)
		c.mu.Lock()
		v.changing = false
		if err != nil {
			if v.view.State == "stopping" {
				v.view.State = view.State
			}
			s.startHealthLocked(v, cmd) //nolint:contextcheck // Health checks and restarts outlive the request; they stop with the service, not the call.
			return nil, err
		}
		view = v.snapshotLocked(c)
	}
	switch req.Op {
	case sandboxproto.OpServiceRestart:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return s.launchServiceLocked(ctx, v, call, false)
	case sandboxproto.OpServiceDelete:
		delete(c.services, name)
		view.State = "removed"
	}
	return view, nil
}

func (s *sandboxServer) launchServiceLocked(ctx context.Context, v *namedService, call *sandboxproto.Call, automatic bool) (any, error) {
	c := s.commands
	run := v.spec
	if automatic {
		run.TimeoutMillis = v.deadline.Sub(c.now()).Milliseconds()
		if run.TimeoutMillis <= 0 {
			v.blockRestartLocked(c, "timeout")
			return v.view, nil
		}
	}
	cmd, err := c.launchLocked(s.commandSpec(run), run, [sha256.Size]byte{})
	if err != nil {
		return nil, err
	}
	previous := v.view
	v.view = api.SandboxService{Name: v.spec.ServiceName, Handle: cmd.handle, StartedAtUnix: cmd.started.UnixMilli(), State: "running", Limits: v.spec.Limits, RestartPolicy: v.spec.RestartPolicy}
	v.view.RestartOnEdit, v.view.EditRestartHistory = v.spec.RestartOnEdit, previous.EditRestartHistory
	if v.spec.HealthCheck != nil {
		v.view.HealthCheck = v.spec.HealthCheck
		v.view.Health = &api.SandboxServiceHealth{State: "unknown"}
		if previous.Health != nil {
			v.view.Health.History = previous.Health.History
		}
	}
	c.services[v.view.Name] = v
	if v.spec.RestartPolicy != nil {
		v.recordLaunchLocked(previous, cmd.started, automatic)
	}
	if automatic && editReplacing(previous) {
		h := v.latestEditLocked()
		h.Replacement, h.State = cmd.handle, "running"
		if v.spec.Ready != nil {
			h.State = "starting"
		}
	}
	v.healthRestart = false
	if v.spec.RestartPolicy != nil || v.spec.HealthCheck != nil {
		go s.watchServiceExit(v, cmd) //nolint:contextcheck // Health checks and restarts outlive the request; they stop with the service, not the call.
	}
	if v.spec.Ready != nil {
		return s.probeServiceLocked(ctx, v, cmd, call)
	}
	return v.snapshotLocked(c), nil
}

// Release the command table while waiting. A stop or restart must be able
// to interrupt a probe. An old probe cannot update a new generation.
func (s *sandboxServer) probeServiceLocked(ctx context.Context, v *namedService, cmd *backgroundCommand, call *sandboxproto.Call) (any, error) {
	c := s.commands
	v.stopHealthLocked()
	wasUnready := v.view.State == "unready"
	v.view.State, v.view.Readiness = "starting", nil
	c.mu.Unlock()
	result, err := s.waitCommandReady(ctx, cmd, *v.spec.Ready, call)
	c.mu.Lock()
	if c.services[v.spec.ServiceName] != v || v.view.Handle != cmd.handle {
		return nil, sandboxError(sandboxproto.CodeCommandConflict, "service changed during readiness check")
	}
	v.snapshotLocked(c)
	if v.view.State == "starting" {
		v.view.State = "unready"
		if result != nil && result.Ready {
			v.view.State = "ready"
			c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceReady, HTTPStatus: result.LastStatus})
		} else if !wasUnready && result != nil && result.Reason == "timeout" {
			c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceUnready, Reason: "timeout", HTTPStatus: result.LastStatus})
		}
	}
	v.view.Readiness = result
	if v.view.State == "ready" || v.view.State == "unready" {
		v.finishEditProbeLocked(cmd.handle, v.view.State)
	}
	c.stack.notifyLocked()
	s.startHealthLocked(v, cmd) //nolint:contextcheck // Health checks and restarts outlive the request; they stop with the service, not the call.
	if err != nil {
		return nil, err
	}
	return v.view, nil
}

// Never start the replacement until the old command has finished draining.
// Finish an accepted stop even when its HTTP client disconnects.
func stopServiceCommand(cmd *backgroundCommand) error {
	select {
	case <-cmd.exited:
		// An old retained handle never authorizes signaling a numeric PID.
	default:
		if err := cmd.proc.signal(syscall.SIGTERM); err != nil {
			return sandboxError(sandboxproto.CodeInternal, "could not stop service")
		}
		if !waitServiceGroup(cmd, sandboxproto.StopGrace) {
			if err := cmd.proc.signal(syscall.SIGKILL); err != nil || !waitServiceGroup(cmd, sandboxproto.StopGrace) {
				return sandboxError(sandboxproto.CodeLimit, "service process group is still stopping")
			}
		}
	}
	select {
	case <-cmd.done:
		return nil
	case <-time.After(sandboxproto.StopGrace + sandboxDrainAfterExit):
		return sandboxError(sandboxproto.CodeLimit, "service is still stopping")
	}
}

func waitServiceGroup(cmd *backgroundCommand, grace time.Duration) bool {
	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	select {
	case <-cmd.exited:
	case <-deadline.C:
		return false
	}
	// A shell may exit on TERM while a worker keeps its port open.
	// Poll only for this bounded stop, never for ordinary status reads.
	for cmd.proc.remainingGroup() {
		select {
		case <-deadline.C:
			return !cmd.proc.remainingGroup()
		case <-time.After(25 * time.Millisecond):
		}
	}
	return true
}
