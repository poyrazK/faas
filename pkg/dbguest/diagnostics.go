package dbguest

import "time"

const (
	DiagnosticsAvailable   = "available"
	DiagnosticsParked      = "parked"
	DiagnosticsUnavailable = "unavailable"
)

type Diagnostics struct {
	State  string          `json:"state"`
	Sample *ActivitySample `json:"sample,omitempty"`
}

// ActivitySample covers one primary. Connection usage is instance-wide,
// while transactions and blocked sessions are scoped to the managed database.
type ActivitySample struct {
	SampledAt                 time.Time            `json:"sampled_at"`
	Connections               int64                `json:"connections"`
	ConnectionLimit           int64                `json:"connection_limit"`
	ActiveTransactions        int64                `json:"active_transactions"`
	OldestActiveTransactionMS int64                `json:"oldest_active_transaction_ms"`
	IdleInTransaction         int64                `json:"idle_in_transaction"`
	OldestIdleTransactionMS   int64                `json:"oldest_idle_transaction_ms"`
	LockWaits                 int64                `json:"lock_waits"`
	BlockedSessions           []LockWait           `json:"blocked_sessions"`
	BlockerSessions           []LockBlockerSession `json:"blocker_sessions,omitempty"`
}

type LockWait struct {
	PID          int32   `json:"pid"`
	BlockingPIDs []int32 `json:"blocking_pids"`
}

type LockBlockerSession struct {
	PID              int32      `json:"pid"`
	State            string     `json:"state"`
	TransactionAgeMS *int64     `json:"transaction_age_ms,omitempty"`
	WaitingOnLock    bool       `json:"waiting_on_lock"`
	ApplicationName  string     `json:"application_name,omitempty"`
	WaitEventType    string     `json:"wait_event_type,omitempty"`
	WaitEvent        string     `json:"wait_event,omitempty"`
	BackendStart     *time.Time `json:"backend_start,omitempty"`
}

// ActivitySQL is a bounded read of the primary's current statistics. The
// observer is excluded from connection usage and the transaction lists.
const ActivitySQL = `BEGIN READ ONLY;
SET LOCAL statement_timeout = '2s';
SET LOCAL search_path = pg_catalog;
WITH sessions AS MATERIALIZED (
    SELECT pid, datname, state, wait_event_type, wait_event, xact_start, application_name, backend_start
    FROM pg_catalog.pg_stat_activity
    WHERE backend_type = 'client backend' AND pid <> pg_catalog.pg_backend_pid()
), target AS MATERIALIZED (
    SELECT pid, state, wait_event_type, wait_event, xact_start, application_name, backend_start
    FROM sessions WHERE datname = current_database()
), blocked AS MATERIALIZED (
    SELECT pid FROM target WHERE wait_event_type = 'Lock'
    ORDER BY xact_start NULLS LAST, pid
    LIMIT 20
), lock_waits AS MATERIALIZED (
    SELECT blocked.pid, ARRAY(
        SELECT DISTINCT blocker FROM unnest(pg_catalog.pg_blocking_pids(blocked.pid)) AS blocker
        ORDER BY blocker LIMIT 20
    ) AS blocking_pids
    FROM blocked
), blocker_pids AS (
    SELECT DISTINCT unnest(blocking_pids) AS pid FROM lock_waits
)
SELECT json_build_object(
    'sampled_at', statement_timestamp(),
    'connections', (SELECT count(*) FROM sessions),
    'connection_limit', current_setting('max_connections')::integer -
        current_setting('superuser_reserved_connections')::integer -
        coalesce(current_setting('reserved_connections', true)::integer, 0),
    'active_transactions', count(*) FILTER (WHERE state = 'active' AND xact_start IS NOT NULL),
    'oldest_active_transaction_ms', greatest(0, coalesce(
        max(extract(epoch FROM statement_timestamp() - xact_start) * 1000) FILTER (WHERE state = 'active'), 0
    ))::bigint,
    'idle_in_transaction', count(*) FILTER (WHERE state IN ('idle in transaction', 'idle in transaction (aborted)')),
    'oldest_idle_transaction_ms', greatest(0, coalesce(
        max(extract(epoch FROM statement_timestamp() - xact_start) * 1000)
            FILTER (WHERE state IN ('idle in transaction', 'idle in transaction (aborted)')), 0
    ))::bigint,
    'lock_waits', count(*) FILTER (WHERE wait_event_type = 'Lock'),
    'blocked_sessions', (SELECT coalesce(json_agg(row_to_json(lock_waits) ORDER BY pid), '[]'::json) FROM lock_waits),
    'blocker_sessions', (SELECT coalesce(json_agg(json_strip_nulls(json_build_object(
        'pid', target.pid,
        'state', target.state,
        'transaction_age_ms', CASE WHEN target.xact_start IS NOT NULL THEN
            greatest(0, extract(epoch FROM statement_timestamp() - target.xact_start) * 1000)::bigint END,
        'waiting_on_lock', coalesce(target.wait_event_type = 'Lock', false),
        'application_name', nullif(left(target.application_name, 64), ''),
        'wait_event_type', nullif(left(target.wait_event_type, 64), ''),
        'wait_event', nullif(left(target.wait_event, 64), ''),
        'backend_start', target.backend_start
    )) ORDER BY target.pid), '[]'::json)
    FROM blocker_pids JOIN target USING (pid)
    WHERE target.state <> 'disabled')
) FROM target;
COMMIT;`
