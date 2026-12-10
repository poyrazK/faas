package api

// The Data API runtime stops its engine before a snapshot and starts it after
// a restore, so no snapshot holds a SQL session (ADR-20261026131131,
// cmd/gregale/templates/data-api/engine.mjs). Every app that runs the runtime
// registers these hooks, whether the CLI or a data pipeline configured it.
const (
	DataAPIBeforeCheckpointPath = "/__gregale/lifecycle/before-checkpoint"
	DataAPIAfterRestorePath     = "/__gregale/lifecycle/after-restore"
)

// DataAPIDefaultPool is the engine pool a Data API runtime uses without
// DATA_API_POOL on an app of ramMB: four from DataAPILargePoolMinRAMMB, two
// below or when the RAM is unknown (0).
func DataAPIDefaultPool(ramMB int) int {
	if ramMB >= DataAPILargePoolMinRAMMB {
		return DataAPILargeDefaultPoolConnections
	}
	return DataAPIDefaultPoolConnections
}

// DataAPIPerInstanceConcurrency is the per_instance_concurrency a Data API
// with an engine pool of pool connections declares (pool zero means the
// default pool for an app of ramMB).
func DataAPIPerInstanceConcurrency(pool, ramMB int) int {
	if pool <= 0 {
		pool = DataAPIDefaultPool(ramMB)
	}
	return pool + DataAPIPerInstanceHeadroom
}

// IsDataAPIDefaultPerInstanceConcurrency reports whether v is a value the CLI
// declares for a default engine pool on some app size, rather than one an
// owner chose with a pool of their own (ADR-20261021180534 amendment 1).
func IsDataAPIDefaultPerInstanceConcurrency(v int) bool {
	return v == DataAPIDefaultPoolConnections+DataAPIPerInstanceHeadroom || v == DataAPILargeDefaultPoolConnections+DataAPIPerInstanceHeadroom
}

// DataAPIPerInstanceAfterRAMChange is the per_instance_concurrency a Data API
// without DATA_API_POOL should declare once its RAM moves from oldRAMMB to
// newRAMMB: its runtime's default pool follows the RAM at the next boot, so a
// stored default for the old size follows too. ok is false when stored is
// not the old size's default (an owner's value stays) or nothing changes.
func DataAPIPerInstanceAfterRAMChange(stored, oldRAMMB, newRAMMB int) (want int, ok bool) {
	if stored == 0 || stored != DataAPIPerInstanceConcurrency(0, oldRAMMB) {
		return 0, false
	}
	if want = DataAPIPerInstanceConcurrency(0, newRAMMB); want == stored {
		return 0, false
	}
	return want, true
}

// IsDataAPILifecycle reports whether the hooks are the Data API runtime's, the
// mark every app that runs it carries.
func IsDataAPILifecycle(before *BeforeCheckpointHook, after *AfterRestoreHook) bool {
	return before != nil && after != nil && before.Path == DataAPIBeforeCheckpointPath && after.Path == DataAPIAfterRestorePath
}

// SetDataAPILifecycle registers the Data API runtime's snapshot hooks.
func (r *UpdateAppRequest) SetDataAPILifecycle() {
	r.BeforeCheckpoint = &BeforeCheckpointHook{Path: DataAPIBeforeCheckpointPath, TimeoutMS: AfterRestoreHookMaxTimeoutMS}
	r.AfterRestore = &AfterRestoreHook{Path: DataAPIAfterRestorePath, TimeoutMS: AfterRestoreHookMaxTimeoutMS}
}
