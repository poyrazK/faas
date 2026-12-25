// Package sched — wake-boot trigger enum (ADR-123).
//
// This file is the single source of truth for the closed `trigger`
// enum that stamps every `wake.boot_started` and `wake.boot_completed`
// event row with the *reason* the instance started. The worker-pool and
// lifecycle callers share this vocabulary with the existing wake producers.
// Every admission path of `Engine.admitAndDispatch` (gateway, floor per-app, floor
// per-deployment, scaleup, targets, cron schedule tick, cron fire-now,
// legacy meterd) each pass one of the constants below. The dashboard,
// CLI, and `apid` wake-timeline endpoint all render the value as-is.
package sched

const (
	// TriggerGateway — a request-driven cold-boot from
	// cmd/gatewayd-internal Edge. This is the highest-priority wake:
	// the customer is waiting on the request and the latency budget
	// from §6.3 applies.
	TriggerGateway = "gateway"

	// TriggerDeploymentSmoke is the authenticated post-readiness verifier.
	// It targets one candidate deployment and may overlap the current stable
	// instance, while remaining subject to node RAM and vCPU admission.
	TriggerDeploymentSmoke = "deployment.smoke"

	// TriggerFloor — pkg/sched/floor per-app tick (legacy pre-#555).
	// Stamped on the cold-start drift repair path.
	TriggerFloor = "floor"

	// TriggerFloorDep — pkg/sched/floor per-deployment sweep
	// (issue #555 / ADR-064 §"Decision"). One of two floor paths.
	TriggerFloorDep = "floor.deployment"

	// TriggerScaleup — pkg/sched/scaleup target-driven (CPU / RPS
	// axis). Distinct from TriggerTargets below — see
	// pkg/sched/scaleup/trigger.go:130 (the `concurrent_requests`
	// axis lives in pkg/sched/targets).
	TriggerScaleup = "scaleup"

	// TriggerTargets — pkg/sched/targets concurrent-requests axis.
	// Distinct from TriggerScaleup so an operator can disambiguate
	// a CPU-driven wake from a concurrent-requests-driven wake.
	TriggerTargets = "targets"

	// TriggerCronSched — pkg/sched/loop 60s tick path. Translated
	// from the internal CronDispatchTrigger="schedule" value at
	// pkg/sched/loop.go:2246 — the cron dispatch trigger is an
	// internal type, this is the external wire enum.
	TriggerCronSched = "cron.schedule"

	// TriggerCronManual — POST /v1/crons/{id}/run (ADR-090). Operator
	// initiated. Translated from CronDispatchTrigger="manual" at the
	// same call site.
	TriggerCronManual = "cron.manual"

	// TriggerMeterd — legacy Engine.Wake path. No current caller
	// stamps it; it remains so historical wake events still decode.
	TriggerMeterd = "meterd"

	// TriggerInvocation — the invocation drain waking an app to deliver
	// queued work: async invoke, managed operations, workflow steps and
	// delayed tasks. It used to stamp TriggerMeterd, so customers saw an
	// internal daemon name as the cause in `gregale wake-timeline` (H8-21).
	TriggerInvocation = "invocation"

	// TriggerMirror — best-effort asynchronous preview/mirror admission.
	TriggerMirror = "mirror"

	// TriggerServiceReplica — replacement admission for a service deployment
	// whose live count fell below its desired replica count.
	TriggerServiceReplica = "service.replica"

	// TriggerWorkerSingleton — initial or replacement admission for the one
	// long-lived worker assigned to a live deployment scope.
	TriggerWorkerSingleton = "worker.singleton"

	// TriggerWorkerPool — backlog-driven reconciliation for a worker fleet.
	// It uses the explicit deployment admission path and is distinct from the
	// singleton lifecycle repair trigger for wake-timeline observability.
	TriggerWorkerPool = "worker.pool"

	// TriggerPrewarm — a durable scheduled/predicted demand-window restore.
	// This distinguishes intentional ahead-of-demand wakes from reactive
	// traffic and permanent min_instances floors in the wake timeline.
	TriggerPrewarm = "prewarm"

	// TriggerSpare — an instance above current demand, kept ready by the app's
	// spare_instances (ADR-20261225150000).
	TriggerSpare = "spare"

	// TriggerAppRestart — explicit customer-requested app restart. The
	// restart parks the current instance(s), captures a fresh snapshot, and
	// wakes one replacement instance.
	TriggerAppRestart = "app.restart"

	// TriggerRuntimeConfigRestart is the durable rolling refresh used after an
	// environment or secret mutation. It permits one candidate to overlap the
	// current serving set while the scheduler converges routes and drains old
	// processes.
	TriggerRuntimeConfigRestart = "runtime_config.restart"

	// TriggerAppWake is an explicit customer pre-warm request from the API or
	// dashboard. It is distinct from request-driven gateway recovery.
	TriggerAppWake = "app.wake"

	// TriggerServiceMesh — a request-driven wake from the node-local service
	// proxy (ADR-196). Another same-account workload called this app over
	// <slug>.svc.gregale and the call is being held while the snapshot
	// restores. It is deliberately distinct from TriggerGateway: the waiter
	// is a peer workload rather than an Internet client, so an operator
	// reading the wake timeline can tell internal fan-out apart from customer
	// traffic when attributing latency or cold-start cost.
	TriggerServiceMesh = "service.mesh"

	// TriggerServiceWakeAhead — an opt-in, speculative wake of a service
	// that a waking caller is measured to call soon after it wakes (ADR-977).
	// It is distinct from TriggerServiceMesh so the wake timeline shows which
	// restores were predictions, and it never parks idle instances for room.
	TriggerServiceWakeAhead = "service.wake_ahead"

	// TriggerEnvironmentBranchWarmStart boots one instance of a new
	// environment branch's workload when it goes live, so the branch's
	// first request is not a cold boot (ADR-20261031193635 amendment
	// 2026-11-29). Like a wake-ahead, it never parks other apps for room.
	TriggerEnvironmentBranchWarmStart = "environment_branch.warm_start"
)
