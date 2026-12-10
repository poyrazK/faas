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
