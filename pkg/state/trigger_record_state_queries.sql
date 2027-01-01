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

-- name: RescueOverdueTriggerRecords :execrows
-- Unfinished records the broker should have handed over again by
-- overdue_before and has not (ADR-20261231200000): they go on from storage.
-- One it hands over later is settled without running again. A record of a work
-- policy may wait for its lane, so it is left alone.
update trigger_records set operator_replay = true
where id in (
  (select r.id from trigger_records r
    where r.trigger_id = sqlc.arg(trigger_id) and r.state in ('pending', 'retry')
      and r.next_fire_at < sqlc.arg(overdue_before)::timestamptz and not r.operator_replay and r.work_policy_name is null
    order by r.next_fire_at limit 100)
  union all
  (select r.id from trigger_records r
    where r.trigger_id = sqlc.arg(trigger_id) and r.state = 'claimed'
      and r.claim_expires_at < sqlc.arg(overdue_before)::timestamptz and not r.operator_replay and r.work_policy_name is null
    order by r.claim_expires_at limit 100)
);
