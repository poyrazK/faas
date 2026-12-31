-- name: ListTriggerRecordsInState :many
-- GET /v1/triggers/{id}/records?state=: ListTriggerRecordsForTrigger narrowed
-- to one state (ADR-20261231100000).
select id, trigger_id, item_identifier, payload, headers, metadata,
       state, attempts, next_fire_at, received_at, last_error,
       last_dispatched_at
from trigger_records
where trigger_id = $1 and state = $2
order by received_at desc
limit $3;
