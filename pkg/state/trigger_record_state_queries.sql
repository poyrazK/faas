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

-- name: RedeliverTriggerRecordsFromStorage :exec
-- Records whose broker no longer has them (ADR-20261231180000): the
-- unfinished ones go on from storage like an operator's replay, keeping their
-- attempts and the time they are due.
update trigger_records set operator_replay = true
where trigger_id = $1 and item_identifier = any(sqlc.arg(item_identifiers)::text[])
  and state in ('pending', 'retry', 'claimed') and not operator_replay;
