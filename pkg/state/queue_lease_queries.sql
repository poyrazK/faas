-- ADR-1140: production pull leases for worker and job queue consumers.

-- name: QueueLeaseLockBinding :one
-- Serializes concurrent lease calls for one binding so max_concurrency holds.
SELECT b.id, b.queue_name, b.max_concurrency FROM queue_bindings b
WHERE b.account_id=sqlc.arg(account_id)::uuid AND b.app_id=sqlc.arg(app_id)::uuid
    AND b.queue_name=sqlc.arg(queue_name)::text AND b.deployment_scope='' AND b.mode='pull'
    AND b.enabled AND b.retired_at IS NULL
ORDER BY b.created_at, b.id LIMIT 1 FOR UPDATE;

-- name: QueueLeaseBindingForQueue :one
-- The production binding the lease path's queue name names now, in any
-- state: a receipt for one of its messages settles under its current name
-- even when the message was sent under the name it had before a rename.
SELECT b.id FROM queue_bindings b
WHERE b.account_id=sqlc.arg(account_id)::uuid AND b.app_id=sqlc.arg(app_id)::uuid
    AND b.queue_name=sqlc.arg(queue_name)::text AND b.deployment_scope=''
ORDER BY b.created_at, b.id LIMIT 1;

-- name: QueueLeaseActiveCount :one
SELECT count(*)::bigint FROM invocations i
WHERE i.app_id=sqlc.arg(app_id)::uuid AND i.source='queue' AND i.environment_id IS NULL
    AND i.state='dispatching' AND i.lease_expires_at>clock_timestamp()
    AND (i.queue_binding_id=sqlc.arg(binding_id)::uuid
        OR (i.queue_binding_id IS NULL AND coalesce(
            agent_legacy_lease_binding(i.id,i.attempts,i.replay_generation)=sqlc.arg(binding_id)::uuid,
            i.queue_name=sqlc.arg(queue_name)::text)));

-- name: QueueLeaseCandidates :many
-- Keep the hosted predicate explicit in each branch. Even a generic plan
-- can then use the partial index for that address form. A boolean OR with
-- a parameter would make the planner scan the native backlog instead.
-- statement_timestamp() is stable and bounds the due index range.
WITH due AS NOT MATERIALIZED (
    SELECT w.id, w.due_at, w.created_at, w.work_policy_name, w.work_key_digest,
           w.work_fairness_digest, w.work_fairness_limit, w.work_sequence,
           w.app_id, w.queue_binding_id, w.queue_name, w.payload
    FROM production_invocation_work w
    WHERE w.app_id=sqlc.arg(app_id)::uuid AND w.source='queue' AND w.state='pending'
      AND w.due_at<=statement_timestamp() AND (w.deadline_at IS NULL OR w.deadline_at>statement_timestamp())
      AND NOT w.quota_reserved
), bound AS NOT MATERIALIZED (
    SELECT w.* FROM due w WHERE w.queue_binding_id=sqlc.arg(binding_id)::uuid
      AND NOT EXISTS (SELECT 1 FROM agent_work_dependencies d
          WHERE d.message_id=w.id AND cardinality(d.remaining_ids)>0)
      -- Skip saturated groups before LIMIT so a page of different keys
      -- in one group cannot hide unrelated work. Mirror lockFairnessClaimTx
      -- across both sources. The locked check still decides admission.
      AND (coalesce(w.work_fairness_limit,0)=0 OR
          (SELECT count(*) FROM invocations f
           WHERE f.app_id=w.app_id AND f.work_policy_name=w.work_policy_name
             AND f.work_fairness_digest=w.work_fairness_digest AND f.state='dispatching'
             AND f.lease_expires_at>statement_timestamp()) +
          (SELECT count(*) FROM trigger_records tr JOIN triggers t ON t.id=tr.trigger_id
           WHERE t.app_id=w.app_id AND tr.work_policy_name=w.work_policy_name
             AND tr.work_fairness_digest=w.work_fairness_digest AND tr.state='claimed'
             AND tr.claim_expires_at>statement_timestamp()) < w.work_fairness_limit)
      -- Mirror KeyedWorkLaneHead across both sources before LIMIT. A
      -- claimed record owns its lane even across replay. Ignore pending
      -- heads the lane lock will expire before checking the sequence.
      AND (w.work_policy_name IS NULL OR (
        NOT EXISTS (
          SELECT 1 FROM invocations o
          WHERE o.app_id=w.app_id AND o.work_policy_name=w.work_policy_name
            AND o.work_key_digest=w.work_key_digest AND o.id<>w.id
            AND o.state IN ('pending','dispatching')
            AND (o.state='dispatching' OR (o.work_sequence<w.work_sequence
              AND (o.attempts>0 OR o.work_expires_at IS NULL OR o.work_expires_at>statement_timestamp()))))
        AND NOT EXISTS (
          SELECT 1 FROM trigger_records tr JOIN triggers t ON t.id=tr.trigger_id
          WHERE t.app_id=w.app_id AND tr.work_policy_name=w.work_policy_name
            AND tr.work_key_digest=w.work_key_digest AND tr.state IN ('pending','retry','claimed')
            AND (tr.state='claimed' OR (tr.work_sequence<w.work_sequence
              AND (tr.attempts>0 OR tr.work_expires_at IS NULL OR tr.work_expires_at>statement_timestamp()))))
      ))
), legacy AS NOT MATERIALIZED (
    SELECT w.* FROM due w WHERE w.queue_binding_id IS NULL
      AND w.queue_name=sqlc.arg(queue_name)::text AND w.work_policy_name IS NULL
)
SELECT c.id, c.work_policy_name, c.work_key_digest, c.work_fairness_digest, c.work_fairness_limit FROM (
    (SELECT w.* FROM bound w WHERE sqlc.arg(hosted)::bool AND agent_queue_payload_fits(w.payload)
     ORDER BY w.due_at, w.created_at, w.id LIMIT sqlc.arg(candidate_limit)::integer)
    UNION ALL
    (SELECT w.* FROM legacy w WHERE sqlc.arg(hosted)::bool AND agent_queue_payload_fits(w.payload)
     ORDER BY w.due_at, w.created_at, w.id LIMIT sqlc.arg(candidate_limit)::integer)
    UNION ALL
    (SELECT w.* FROM bound w WHERE NOT sqlc.arg(hosted)::bool
       AND NOT EXISTS (SELECT 1 FROM agent_work_contracts k WHERE k.message_id=w.id)
     ORDER BY w.due_at, w.created_at, w.id LIMIT sqlc.arg(candidate_limit)::integer)
    UNION ALL
    (SELECT w.* FROM legacy w WHERE NOT sqlc.arg(hosted)::bool
       AND NOT EXISTS (SELECT 1 FROM agent_work_contracts k WHERE k.message_id=w.id)
     ORDER BY w.due_at, w.created_at, w.id LIMIT sqlc.arg(candidate_limit)::integer)
) c
ORDER BY c.due_at, c.created_at, c.id LIMIT sqlc.arg(candidate_limit)::integer;

-- name: QueueLeaseClaimInvocation :one
WITH lease_clock AS MATERIALIZED (SELECT clock_timestamp() AS at)
UPDATE invocations i SET state='dispatching', received_at=COALESCE(i.received_at, lease_clock.at),
    lease_expires_at=lease_clock.at+make_interval(secs => sqlc.arg(lease_seconds)::integer),
    attempts=i.attempts+1, instance_id=sqlc.narg(instance_id)::text
FROM lease_clock
WHERE i.id=sqlc.arg(id)::uuid AND i.app_id=sqlc.arg(app_id)::uuid AND i.source='queue'
    AND i.state='pending' AND NOT i.quota_reserved AND i.environment_id IS NULL
    AND i.due_at<=lease_clock.at AND (i.deadline_at IS NULL OR i.deadline_at>lease_clock.at)
    AND NOT EXISTS (SELECT 1 FROM agent_work_dependencies d
        WHERE d.message_id=i.id AND cardinality(d.remaining_ids)>0)
    -- ADR-20261112200000: a push verification canary left behind by a
    -- push-to-pull switch is not a job for a pull worker.
    AND NOT EXISTS (SELECT 1 FROM queue_binding_canaries c WHERE c.id=i.id)
RETURNING i.*;

-- name: QueueLeaseExhaustInvocation :execrows
-- A message whose leases kept expiring has no attempts left to lease.
UPDATE invocations SET state='dead_letter', outcome='dead_letter', completed_at=clock_timestamp(),
    last_error='queue lease attempt budget exhausted after lease expiry', lease_expires_at=NULL, instance_id=NULL,
    outcome_code='queue_lease_attempts_exhausted'
WHERE id=sqlc.arg(id)::uuid AND app_id=sqlc.arg(app_id)::uuid AND state='pending' AND attempts=sqlc.arg(attempt)::integer;

-- name: ExpiredQueueLeases :many
-- ADR-20261101093812: pull leases that lapsed, with what their attempt budget
-- comes from. A lease on the message's last attempt dead-letters when it
-- lapses instead of waiting, pending, for a lease call that may never come.
SELECT i.id, i.attempts, i.retry_policy, coalesce(a.plan, o.plan, '')::text AS plan
FROM invocations i
JOIN invocation_queue_lease_receipts r ON r.invocation_id = i.id AND r.attempt = i.attempts
    AND r.replay_generation = i.replay_generation
LEFT JOIN accounts a ON a.id = i.account_id
LEFT JOIN orgs o ON o.id = i.account_id AND NOT o.personal_org AND o.resource_ownership_enabled
WHERE i.state = 'dispatching' AND i.source = 'queue' AND i.environment_id IS NULL AND NOT i.quota_reserved
    AND i.lease_expires_at IS NOT NULL AND i.lease_expires_at <= sqlc.arg(now_at)::timestamptz
ORDER BY i.lease_expires_at, i.id
LIMIT sqlc.arg(batch_limit)::integer
FOR UPDATE OF i SKIP LOCKED;

-- name: ExhaustExpiredQueueLease :execrows
UPDATE invocations SET state='dead_letter', outcome='dead_letter', completed_at=clock_timestamp(),
    last_error='queue lease attempt budget exhausted after lease expiry', lease_expires_at=NULL, instance_id=NULL,
    outcome_code='queue_lease_attempts_exhausted'
WHERE id=sqlc.arg(id)::uuid AND state='dispatching' AND NOT quota_reserved AND attempts=sqlc.arg(attempt)::integer
    AND lease_expires_at <= sqlc.arg(now_at)::timestamptz;

-- name: UpsertQueueLeaseReceipt :exec
INSERT INTO invocation_queue_lease_receipts(invocation_id, attempt, replay_generation, token_hash, issued_at, lease_expires_at)
VALUES (sqlc.arg(invocation_id)::uuid, sqlc.arg(attempt)::integer, sqlc.arg(replay_generation)::bigint,
    sqlc.arg(token_hash)::text, clock_timestamp(), sqlc.arg(lease_expires_at)::timestamptz)
ON CONFLICT (invocation_id) DO UPDATE SET attempt=excluded.attempt, replay_generation=excluded.replay_generation,
    token_hash=excluded.token_hash, issued_at=excluded.issued_at, lease_expires_at=excluded.lease_expires_at;

-- name: ReadQueueLeaseReceipt :one
SELECT * FROM invocation_queue_lease_receipts WHERE invocation_id=$1;

-- name: DeleteQueueLeaseReceipt :exec
DELETE FROM invocation_queue_lease_receipts WHERE invocation_id=$1;

-- name: LockQueueLeaseInvocation :one
SELECT i.* FROM invocations i WHERE i.id=$1 FOR UPDATE OF i;

-- name: QueueLeaseClock :one
SELECT clock_timestamp()::timestamptz AS wall_time;

-- name: ExtendQueueLeaseInvocation :one
UPDATE invocations SET lease_expires_at=clock_timestamp()+make_interval(secs => sqlc.arg(lease_seconds)::integer)
WHERE id=sqlc.arg(id)::uuid AND state='dispatching' AND attempts=sqlc.arg(attempt)::integer
    AND replay_generation=sqlc.arg(replay_generation)::bigint AND lease_expires_at>clock_timestamp()
RETURNING lease_expires_at;

-- name: ExtendQueueLeaseReceipt :exec
UPDATE invocation_queue_lease_receipts SET lease_expires_at=sqlc.arg(lease_expires_at)::timestamptz
WHERE invocation_id=sqlc.arg(invocation_id)::uuid;

-- name: RetryQueueLeaseInvocation :execrows
UPDATE invocations SET state=sqlc.arg(state)::text, outcome=sqlc.narg(outcome)::text, last_error=sqlc.arg(last_error)::text,
    completed_at=sqlc.narg(completed_at)::timestamptz, due_at=sqlc.arg(due_at)::timestamptz,
    lease_expires_at=NULL, instance_id=NULL
WHERE id=sqlc.arg(id)::uuid AND state='dispatching' AND attempts=sqlc.arg(attempt)::integer
    AND replay_generation=sqlc.arg(replay_generation)::bigint AND lease_expires_at>clock_timestamp();

-- name: QueueLeasesByInstance :many
SELECT instance_id::text AS instance_id, count(*)::bigint AS leases FROM invocations
WHERE app_id=sqlc.arg(app_id)::uuid AND source='queue' AND state='dispatching'
    AND lease_expires_at>clock_timestamp() AND instance_id IS NOT NULL
GROUP BY instance_id;

-- name: QueueBindingHasKeyedWork :one
-- ADR-20261112200000: keyed messages a push binding accepted, which a pull
-- lease would never take.
SELECT EXISTS (SELECT 1 FROM invocations
    WHERE queue_binding_id=sqlc.arg(binding_id)::uuid AND source='queue'
      AND state IN ('pending','dispatching') AND work_policy_name IS NOT NULL)::boolean AS keyed;

-- name: ReleaseQueueLeaseInvocation :execrows
-- ADR-20261112200000: a lease whose consumer went away before the response
-- reached it returns to pending with the attempt it never used.
UPDATE invocations SET state='pending', attempts=attempts-1, lease_expires_at=NULL, instance_id=NULL
WHERE id=sqlc.arg(id)::uuid AND app_id=sqlc.arg(app_id)::uuid AND source='queue' AND state='dispatching'
    AND attempts=sqlc.arg(attempt)::integer AND attempts>0 AND replay_generation=sqlc.arg(replay_generation)::bigint;

-- name: DeleteQueueLeaseReceiptForAttempt :exec
DELETE FROM invocation_queue_lease_receipts
WHERE invocation_id=sqlc.arg(invocation_id)::uuid AND attempt=sqlc.arg(attempt)::integer;

-- ADR-20261214193800. Validate the live production endpoint and callback
-- cutoff for both synchronous calls and resumed waiters.
-- name: AgentQueueRoute :one
-- Replay a committed mutation against its original binding even after
-- name reuse. The store still checks the full request hash and issuer.
-- A positive wait can finish immediately. Only next_attempt_at marks
-- a parked call. Resumes and new calls resolve the requested name.
SELECT r.app_id,r.org_id,b.id AS binding_id,b.queue_name,b.max_concurrency,b.retry_policy,a.retry_policy AS app_retry_policy,
       (prior.id IS NOT NULL OR result.id IS NOT NULL)::boolean AS receipt_replay
FROM agent_lock_routes r JOIN apps a ON a.id=r.app_id
 LEFT JOIN agent_queue_calls prior ON prior.endpoint_id=r.endpoint_id AND prior.thread_id=sqlc.arg(thread_id)
   AND prior.tool_call_id=sqlc.arg(tool_call_id) AND prior.operation=sqlc.arg(receipt_operation)::text
   AND prior.receipt IS NOT NULL AND prior.next_attempt_at IS NULL
   AND prior.account_id=r.account_id AND prior.app_id=r.app_id
 LEFT JOIN agent_result_calls result ON result.endpoint_id=r.endpoint_id AND result.thread_id=sqlc.arg(thread_id)
   AND result.tool_call_id=sqlc.arg(tool_call_id) AND result.operation=sqlc.arg(receipt_operation)::text
   AND result.receipt IS NOT NULL AND result.next_attempt_at IS NULL AND result.account_id=r.account_id
 JOIN queue_bindings b ON b.app_id=r.app_id AND b.account_id=r.account_id
WHERE r.account_id=sqlc.arg(account_id) AND r.endpoint_id=sqlc.arg(endpoint_id)
 -- loadResultCall hashes the exact stored routing bytes and binding UUID.
 -- This also identifies the original queue for receipts issued before a rename.
 AND (b.id=prior.binding_id
   OR (result.id IS NOT NULL AND sha256(result.routing || uuid_send(b.id))=result.request_hash)
   OR (prior.id IS NULL AND result.id IS NULL AND b.queue_name=sqlc.arg(queue_name)))
 AND b.deployment_scope='' AND b.mode='pull' AND b.enabled AND b.retired_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations c WHERE c.endpoint_id=r.endpoint_id
   AND c.thread_id=sqlc.arg(thread_id) AND c.revoked_at>=sqlc.arg(issued_at)::timestamptz)
ORDER BY b.created_at,b.id LIMIT 1;

-- name: LockAgentQueueCalls :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent-queues:' || sqlc.arg(account_id)::text,0));

-- name: AgentQueueCallByKey :one
SELECT * FROM agent_queue_calls WHERE endpoint_id=$1 AND thread_id=$2 AND tool_call_id=$3 FOR UPDATE;

-- name: AgentQueueClaimByID :one
SELECT * FROM agent_queue_calls WHERE id=$1 AND endpoint_id=$2 AND thread_id=$3 AND operation='claim_work' FOR UPDATE;

-- name: AgentQueueDailyCalls :one
SELECT ((SELECT count(*) FROM agent_queue_calls WHERE account_id=sqlc.arg(account_id)::uuid AND created_at>statement_timestamp()-interval '24 hours')
      + (SELECT count(*) FROM agent_result_calls WHERE account_id=sqlc.arg(account_id)::uuid AND created_at>statement_timestamp()-interval '24 hours'))::int AS calls;

-- name: AgentQueueWaiters :one
-- Retried deliveries keep their slot until acknowledged, even across the daily cutoff.
SELECT ((SELECT count(*) FROM agent_queue_calls WHERE account_id=sqlc.arg(account_id)::uuid AND next_attempt_at IS NOT NULL)
      + (SELECT count(*) FROM agent_result_calls WHERE account_id=sqlc.arg(account_id)::uuid AND next_attempt_at IS NOT NULL))::int AS waiting;

-- name: InsertAgentQueueCall :one
INSERT INTO agent_queue_calls(account_id,app_id,org_id,endpoint_id,thread_id,tool_call_id,binding_id,queue_name,
 operation,issued_at,request_hash,routing,wait_until)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING *;

-- name: DeleteEmptyAgentPoolClaim :execrows
-- Remove only the provisional receipt. The poll may also have exhausted
-- earlier messages or expired a work lane. Those changes must commit.
DELETE FROM agent_queue_calls WHERE id=$1 AND operation='claim_work'
 AND receipt IS NULL AND lease_fingerprint IS NULL AND wait_until IS NULL;

-- name: SaveAgentQueueResult :exec
UPDATE agent_queue_calls SET receipt=$2,lease_fingerprint=$3,next_attempt_at=$4 WHERE id=$1;

-- name: ClaimAgentQueueWaiters :many
WITH results AS (
 UPDATE agent_result_calls c SET next_attempt_at=clock_timestamp()+interval '30 seconds'
 WHERE c.id IN (SELECT w.id FROM agent_result_calls w WHERE w.next_attempt_at<=statement_timestamp()
 ORDER BY w.next_attempt_at,w.id LIMIT sqlc.arg(batch_size)::int FOR UPDATE SKIP LOCKED)
 RETURNING c.id,c.routing,c.issued_at
), claims AS (
UPDATE agent_queue_calls c SET next_attempt_at=clock_timestamp()+interval '30 seconds'
 WHERE c.id IN (SELECT w.id FROM agent_queue_calls w WHERE w.next_attempt_at<=statement_timestamp()
 ORDER BY w.next_attempt_at,w.id LIMIT sqlc.arg(batch_size)::int FOR UPDATE SKIP LOCKED)
 RETURNING c.id,c.routing,c.issued_at
)
SELECT id,routing,issued_at FROM claims UNION ALL SELECT id,routing,issued_at FROM results;

-- name: AckAgentQueueWaiter :exec
WITH ack AS (UPDATE agent_result_calls SET next_attempt_at=NULL WHERE id=sqlc.arg(id)::uuid)
UPDATE agent_queue_calls SET next_attempt_at=NULL WHERE id=sqlc.arg(id)::uuid;

-- name: AgentQueueDepth :one
SELECT count(*) FILTER (WHERE i.state='pending')::bigint AS pending,
       count(*) FILTER (WHERE i.state='pending' AND i.due_at>statement_timestamp())::bigint AS delayed,
       count(*) FILTER (WHERE i.state='dispatching' AND i.lease_expires_at>statement_timestamp())::bigint AS in_flight,
       count(*) FILTER (WHERE i.state='dead_letter')::bigint AS dead_letter
FROM production_invocation_work i
WHERE i.app_id=sqlc.arg(app_id)::uuid AND i.account_id=sqlc.arg(account_id)::uuid AND i.source='queue'
 AND i.state IN ('pending','dispatching','dead_letter')
 AND (i.queue_binding_id=sqlc.arg(binding_id)::uuid OR (i.queue_binding_id IS NULL AND coalesce(
     CASE WHEN i.state='dispatching' THEN agent_legacy_lease_binding(i.id,i.attempts,i.replay_generation) END
       =sqlc.arg(binding_id)::uuid, i.queue_name=sqlc.arg(queue_name)::text)));

-- name: SweepAgentQueueCalls :exec
WITH swept AS (DELETE FROM agent_result_calls WHERE id IN (
 SELECT c.id FROM agent_result_calls c WHERE c.created_at<sqlc.arg(cutoff)::timestamptz
 ORDER BY c.created_at LIMIT 512 FOR UPDATE SKIP LOCKED))
DELETE FROM agent_queue_calls WHERE id IN (
 SELECT c.id FROM agent_queue_calls c WHERE c.created_at<sqlc.arg(cutoff)::timestamptz
 ORDER BY c.created_at LIMIT 512 FOR UPDATE SKIP LOCKED);

-- ADR-20261214201500. Agent producers retain only an ordered index into
-- the native queue and the explicit output submitted with a successful ack.
-- name: InsertAgentWorkItem :exec
INSERT INTO agent_work_items(message_id,producer_id,position_index) VALUES ($1,$2,$3);

-- ADR-20261215160800. Immutable requirements follow the producer receipt.
-- name: HasAgentWorkContract :one
SELECT EXISTS(SELECT 1 FROM agent_work_contracts WHERE message_id=$1) AS configured;

-- name: InsertAgentWorkContract :exec
INSERT INTO agent_work_contracts(message_id,result_schema,required_artifacts)
VALUES (sqlc.arg(message_id)::uuid,sqlc.narg(result_schema)::bytea,sqlc.arg(required_artifacts)::text[]);

-- The caller has verified the matching claim and locked the invocation.
-- Never treat an expired or revoked contract as unconstrained work.
-- name: LockAgentWorkContract :one
SELECT k.result_schema,k.required_artifacts,k.checked_claim_id,k.validation_errors,
  (p.created_at+interval '48 hours'>clock_timestamp()
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
    AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at))::bool AS live
FROM agent_work_contracts k JOIN agent_work_items w ON w.message_id=k.message_id
 JOIN agent_queue_calls p ON p.id=w.producer_id
WHERE k.message_id=$1 FOR UPDATE OF k;

-- name: RecordAgentWorkValidation :execrows
UPDATE agent_work_contracts k SET checked_claim_id=sqlc.arg(claim_id)::uuid,
 validation_errors=sqlc.narg(validation_errors)::bytea
FROM invocations i WHERE i.id=k.message_id AND k.message_id=sqlc.arg(message_id)::uuid
 AND i.state='dispatching' AND i.lease_expires_at>clock_timestamp();

-- Preview the same output target as FinishAgentWork without writing a result.
-- Sharing also needs the live producer checked by AgentWorkProducer.
-- name: CanFinishAgentWork :one
SELECT EXISTS (
 SELECT 1 FROM agent_work_items w JOIN agent_queue_calls c ON c.id=w.producer_id
 WHERE w.message_id=sqlc.arg(message_id)::uuid AND w.finished_at IS NULL
 AND c.account_id=sqlc.arg(account_id)::uuid AND c.app_id=sqlc.arg(app_id)::uuid AND c.binding_id=sqlc.arg(binding_id)::uuid
 AND c.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
 AND (NOT sqlc.arg(share_artifacts)::bool OR (c.created_at+interval '48 hours'>statement_timestamp()
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=c.endpoint_id
   AND v.thread_id=c.thread_id AND v.revoked_at>=c.issued_at)))
) AS eligible;

-- name: FinishAgentWork :execrows
UPDATE agent_work_items w SET result_data=sqlc.narg(result_data)::bytea,artifact_ids=sqlc.arg(artifact_ids)::uuid[],finished_at=clock_timestamp()
 FROM agent_queue_calls c WHERE c.id=w.producer_id AND w.message_id=sqlc.arg(message_id)::uuid
 AND c.account_id=sqlc.arg(account_id)::uuid AND c.app_id=sqlc.arg(app_id)::uuid AND c.binding_id=sqlc.arg(binding_id)::uuid
 AND c.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid AND w.finished_at IS NULL;

-- name: AgentWorkArtifactOwned :one
SELECT EXISTS (SELECT 1 FROM agent_ready_artifacts f
 WHERE f.id=$1 AND f.account_id=$2 AND f.app_id=$3 AND f.endpoint_id=$4 AND f.thread_id=$5
 AND f.issuer_org=$6 AND f.issuer_account=$7 AND f.issuer_revision=$8)::boolean AS owned;

-- ADR-20261215071800. Attachments and reader changes run inside the
-- corresponding enqueue, claim or completion transaction.
-- name: InsertAgentWorkFile :exec
INSERT INTO agent_work_files(message_id,artifact_id,direction,position_index,reader_call_id,issuer_org,issuer_account,issuer_revision)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8);

-- name: BindAgentWorkInputs :many
WITH reset_outputs AS (
 DELETE FROM agent_work_publications WHERE message_id=sqlc.arg(message_id)::uuid
   AND published_at IS NULL AND claim_id<>sqlc.arg(claim_id)::uuid
), dependencies AS (
 UPDATE agent_work_dependencies SET reader_call_id=sqlc.arg(claim_id)::uuid,
   issuer_org=sqlc.arg(issuer_org)::text,issuer_account=sqlc.arg(issuer_account)::text,
   issuer_revision=sqlc.arg(issuer_revision)::bigint
 WHERE message_id=sqlc.arg(message_id)::uuid AND cardinality(remaining_ids)=0
), bound AS (
 UPDATE agent_work_files g SET reader_call_id=sqlc.arg(claim_id)::uuid,issuer_org=sqlc.arg(issuer_org)::text,
   issuer_account=sqlc.arg(issuer_account)::text,issuer_revision=sqlc.arg(issuer_revision)::bigint
 FROM agent_work_items w JOIN agent_queue_calls p ON p.id=w.producer_id
 WHERE g.message_id=w.message_id AND g.message_id=sqlc.arg(message_id)::uuid AND g.direction='input'
 AND p.account_id=sqlc.arg(account_id)::uuid AND p.app_id=sqlc.arg(app_id)::uuid AND p.binding_id=sqlc.arg(binding_id)::uuid
 AND p.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
 AND p.created_at+interval '48 hours'>statement_timestamp()
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
    AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at)
 RETURNING g.artifact_id,g.position_index
)
SELECT artifact_id FROM bound ORDER BY position_index;

-- ADR-20261215140800. The caller holds the native lease lock. Only a
-- successful completion by this exact claim can expose a publication.
-- name: StagedAgentWorkArtifacts :many
SELECT p.id,p.name,p.artifact_id,p.slot,
 EXISTS(SELECT 1 FROM agent_ready_artifacts f WHERE f.id=p.artifact_id AND f.expires_at>clock_timestamp()) AS available
 FROM agent_work_publications p
 WHERE p.message_id=$1 AND p.claim_id=$2 AND p.published_at IS NULL ORDER BY p.slot;

-- name: StageAgentWorkArtifact :one
INSERT INTO agent_work_publications(message_id,claim_id,artifact_id,name,slot)
 SELECT w.message_id,sqlc.arg(claim_id)::uuid,sqlc.arg(artifact_id)::uuid,sqlc.arg(name)::text,sqlc.arg(slot)::int
 FROM agent_work_items w JOIN agent_queue_calls p ON p.id=w.producer_id
 JOIN invocations i ON i.id=w.message_id AND i.state='dispatching'
 WHERE w.message_id=sqlc.arg(message_id)::uuid AND w.finished_at IS NULL
   AND p.account_id=sqlc.arg(account_id)::uuid AND p.app_id=sqlc.arg(app_id)::uuid
   AND p.binding_id=sqlc.arg(binding_id)::uuid AND p.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
   AND p.created_at+interval '48 hours'>clock_timestamp() AND i.lease_expires_at>clock_timestamp()
   AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
      AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at)
 RETURNING id;

-- name: PublishAgentWorkArtifacts :one
WITH published AS (
 UPDATE agent_work_publications SET published_at=clock_timestamp()
 WHERE message_id=$1 AND claim_id=$2 AND published_at IS NULL RETURNING artifact_id
)
SELECT NOT EXISTS (SELECT 1 FROM published p
 LEFT JOIN agent_ready_artifacts f ON f.id=p.artifact_id WHERE f.id IS NULL OR f.expires_at<=clock_timestamp()
) AS valid;

-- name: ListAgentDependencyArtifacts :many
SELECT publication_id,producer_id,name,artifact_id,position_index::int AS position_index,
 expires_at::timestamptz AS expires_at,receipt FROM agent_dependency_artifacts
 WHERE claim_id=sqlc.arg(claim_id)::uuid AND message_id=sqlc.arg(message_id)::uuid
 AND position_index>sqlc.arg(after_slot)::int ORDER BY position_index LIMIT sqlc.arg(page_size)::int;

-- name: AgentWorkArtifactLineage :many
SELECT o.id,o.name,o.artifact_id,o.published_at,u.consumer_id,u.imported_at
 FROM agent_work_publications o LEFT JOIN agent_work_artifact_uses u ON u.publication_id=o.id
 WHERE o.message_id=sqlc.arg(message_id)::uuid AND o.published_at IS NOT NULL
 AND (sqlc.narg(artifact_id)::uuid IS NULL OR o.artifact_id=sqlc.narg(artifact_id)::uuid)
 ORDER BY o.slot,u.imported_at,u.consumer_id
 LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(after_row)::int;

-- name: AgentWorkProducer :one
SELECT p.id,p.routing FROM agent_work_items w JOIN agent_queue_calls p ON p.id=w.producer_id
WHERE w.message_id=$1 AND p.created_at+interval '48 hours'>statement_timestamp()
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
   AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at);

-- name: AgentSharedWorkOutputs :many
SELECT g.message_id,g.artifact_id FROM agent_work_files g
JOIN agent_file_access a ON a.message_id=g.message_id AND a.id=g.artifact_id AND a.direction=g.direction
JOIN agent_ready_artifacts f ON f.id=g.artifact_id
WHERE g.direction='output' AND g.message_id=ANY(sqlc.arg(message_ids)::uuid[])
 AND a.endpoint_id=sqlc.arg(endpoint_id)::uuid AND a.thread_id=sqlc.arg(thread_id)::text
 AND a.issuer_org=sqlc.arg(issuer_org)::text AND a.issuer_account=sqlc.arg(issuer_account)::text
 AND a.issuer_revision=sqlc.arg(issuer_revision)::bigint
ORDER BY g.message_id,g.position_index;

-- ADR-20261215113800. The caller locked and verified the worker's claim
-- and native invocation. Retain the producer row through the checkpoint write.
-- name: LockAgentWorkCheckpoint :one
SELECT coalesce(k.version,0)::bigint AS version,k.state_data,
 coalesce(k.completed,0)::int AS completed,coalesce(k.total,0)::int AS total,k.updated_at
 FROM agent_work_items w JOIN agent_queue_calls p ON p.id=w.producer_id
 LEFT JOIN agent_work_checkpoints k ON k.message_id=w.message_id
 WHERE w.message_id=sqlc.arg(message_id)::uuid AND w.finished_at IS NULL
 AND p.account_id=sqlc.arg(account_id)::uuid AND p.app_id=sqlc.arg(app_id)::uuid
 AND p.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid AND p.binding_id=sqlc.arg(binding_id)::uuid
 AND p.operation='enqueue' AND p.created_at+interval '48 hours'>statement_timestamp()
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=p.endpoint_id
   AND v.thread_id=p.thread_id AND v.revoked_at>=p.issued_at)
 FOR UPDATE OF w;

-- A clear leaves a higher version but no bytes. The invocation lock
-- blocks redelivery and settlement. Recheck wall time after taking locks.
-- name: PutAgentWorkCheckpoint :one
INSERT INTO agent_work_checkpoints AS k(message_id,version,state_data,completed,total)
 SELECT i.id,1,sqlc.narg(state_data)::bytea,sqlc.arg(completed)::int,sqlc.arg(total)::int
 FROM invocations i WHERE i.id=sqlc.arg(message_id)::uuid AND i.state='dispatching'
 AND i.lease_expires_at>clock_timestamp()
 ON CONFLICT (message_id) DO UPDATE SET version=k.version+1,state_data=excluded.state_data,
 completed=excluded.completed,total=excluded.total,updated_at=clock_timestamp()
 WHERE k.version=sqlc.arg(if_version)::bigint
 RETURNING k.version,k.updated_at;

-- ADR-20261215125900. Serialize dependency registration with native acks.
-- A later statement sees any completion that raced the lock acquisition.
-- name: LockAgentPrerequisites :many
-- Older writers may have left links on cancelled jobs. Only a child
-- still waiting for this parent consumes a fan-out slot.
SELECT i.id,(SELECT count(*) FROM agent_work_dependencies d
 JOIN invocations child ON child.id=d.message_id AND child.state='pending'
 WHERE d.remaining_ids @> ARRAY[i.id] AND d.expires_at>statement_timestamp())::int AS dependents
FROM invocations i
WHERE i.id=ANY(sqlc.arg(ids)::uuid[]) AND i.source='queue'
 AND i.account_id=sqlc.arg(account_id)::uuid AND i.app_id=sqlc.arg(app_id)::uuid
 AND i.queue_binding_id=sqlc.arg(binding_id)::uuid
ORDER BY i.id FOR SHARE OF i;

-- name: InsertAgentWorkDependencies :exec
INSERT INTO agent_work_dependencies(message_id,prerequisite_ids,remaining_ids,expires_at) VALUES ($1,$2,$3,$4);

-- A distant due time also keeps the job out of due indexes on older hosts.
-- name: HoldAgentWork :execrows
UPDATE invocations SET due_at='9999-12-31 00:00:00+00'::timestamptz
 WHERE id=$1 AND state='pending' AND source='queue' AND attempts=0;

-- name: ExpireHeldAgentWork :exec
WITH expired AS (
 UPDATE invocations SET state='cancelled',completed_at=clock_timestamp() WHERE id IN (
  SELECT d.message_id FROM agent_work_dependencies d JOIN invocations i ON i.id=d.message_id
  WHERE cardinality(d.remaining_ids)>0 AND d.expires_at<=statement_timestamp()
  AND i.state='pending' AND i.source='queue'
  ORDER BY d.expires_at,d.message_id LIMIT 512 FOR UPDATE OF d,i SKIP LOCKED
 ) RETURNING id
)
UPDATE agent_work_dependencies SET remaining_ids='{}' WHERE message_id IN (SELECT id FROM expired);

-- name: AgentWorkRows :many
SELECT w.message_id,w.position_index,w.result_data,w.artifact_ids,w.finished_at,
 c.id AS producer_id,c.routing,c.issued_at,c.created_at,d.prerequisite_ids,
 coalesce(k.version,0)::bigint AS checkpoint_version,coalesce(k.completed,0)::int AS checkpoint_completed,
 coalesce(k.total,0)::int AS checkpoint_total,k.updated_at AS checkpoint_updated_at,
 CASE WHEN i.state='pending' AND cardinality(d.remaining_ids)>0 THEN 'blocked'
 ELSE coalesce(i.state,'unavailable') END::text AS job_state,coalesce(i.attempts,0)::int AS attempts
 FROM agent_work_items w JOIN agent_queue_calls c ON c.id=w.producer_id
 LEFT JOIN agent_work_dependencies d ON d.message_id=w.message_id
 LEFT JOIN agent_work_checkpoints k ON k.message_id=w.message_id AND sqlc.arg(with_progress)::bool
 LEFT JOIN invocations i ON i.id=w.message_id AND i.account_id=c.account_id
 AND i.app_id=c.app_id AND i.queue_binding_id=c.binding_id AND i.source='queue'
 WHERE c.account_id=sqlc.arg(account_id)::uuid AND c.app_id=sqlc.arg(app_id)::uuid
 AND c.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid AND c.binding_id=sqlc.arg(binding_id)::uuid
 AND c.endpoint_id=sqlc.arg(endpoint_id)::uuid AND c.thread_id=sqlc.arg(thread_id)::text
 AND c.operation='enqueue'
 AND (NOT sqlc.arg(require_live)::bool OR (c.created_at+interval '48 hours'>statement_timestamp()
 AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations v WHERE v.endpoint_id=c.endpoint_id
   AND v.thread_id=c.thread_id AND v.revoked_at>=c.issued_at)))
 AND (c.id=sqlc.narg(batch_id)::uuid OR w.message_id=ANY(sqlc.arg(ids)::uuid[]))
 ORDER BY array_position(sqlc.arg(ids)::uuid[],w.message_id),w.position_index;

-- name: LockAgentCancellationHolds :exec
-- Use the parent completion trigger's lock order, child links before
-- invocations. The caller has already verified the producer's selection.
SELECT d.message_id FROM agent_work_dependencies d JOIN agent_work_items w ON w.message_id=d.message_id
 WHERE (w.producer_id=sqlc.narg(batch_id)::uuid OR w.message_id=sqlc.narg(message_id)::uuid)
 AND cardinality(d.remaining_ids)>0 ORDER BY d.message_id FOR UPDATE OF d;

-- name: CancelAgentWork :many
-- Retain prerequisite_ids for history. Remove only the cancelled child's
-- outstanding links, leaving jobs which depend on it blocked.
WITH cancelled AS (
 UPDATE invocations i SET state='cancelled',completed_at=clock_timestamp(),lease_expires_at=NULL,instance_id=NULL
 FROM agent_work_items w WHERE i.id=w.message_id
 AND (w.producer_id=sqlc.narg(batch_id)::uuid OR w.message_id=sqlc.narg(message_id)::uuid)
 AND i.account_id=sqlc.arg(account_id)::uuid AND i.app_id=sqlc.arg(app_id)::uuid AND i.queue_binding_id=sqlc.arg(binding_id)::uuid
 AND i.state IN ('pending','dispatching') AND i.source='queue' AND NOT i.quota_reserved AND i.work_policy_name IS NULL
 RETURNING i.id
), detached AS (
 UPDATE agent_work_dependencies SET remaining_ids='{}'
 WHERE message_id IN (SELECT id FROM cancelled) AND cardinality(remaining_ids)>0
)
SELECT id FROM cancelled;

-- name: AgentResultCallByKey :one
SELECT * FROM agent_result_calls WHERE endpoint_id=$1 AND thread_id=$2 AND tool_call_id=$3 FOR UPDATE;

-- name: InsertAgentResultCall :one
INSERT INTO agent_result_calls(account_id,endpoint_id,thread_id,tool_call_id,operation,issued_at,request_hash,routing,wait_until)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING *;

-- name: SaveAgentResultCall :exec
UPDATE agent_result_calls SET receipt=$2,next_attempt_at=$3 WHERE id=$1;

-- ADR-20261215074800. Administrative calls and assignments take the same
-- account admission lock as ordinary pull claims.
-- name: AgentPoolWorkerRoute :one
SELECT w.endpoint_id FROM agent_worker_routes w
 JOIN managed_realtime_endpoints e ON e.id=sqlc.arg(owner_endpoint)::uuid
 WHERE w.account_id=sqlc.arg(account_id)::uuid AND w.app_id=sqlc.arg(app_id)::uuid
 AND w.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid AND w.worker=sqlc.arg(worker)::text
 AND w.endpoint_id<>e.id AND coalesce(e.slug,'') NOT LIKE 'worker-%';

-- name: AgentPoolUsage :one
SELECT (SELECT count(*)::int FROM agent_worker_pools p WHERE p.account_id=sqlc.arg(account_id)::uuid
        AND p.state<>'deleted' AND p.expires_at>statement_timestamp())::int AS pools,
       (SELECT count(*)::int FROM agent_worker_pool_calls c JOIN agent_worker_pools p ON p.id=c.pool_id
        WHERE p.account_id=sqlc.arg(account_id)::uuid AND c.created_at>statement_timestamp()-interval '24 hours')::int AS calls;

-- name: AgentPoolCallByKey :one
SELECT * FROM agent_worker_pool_calls WHERE endpoint_id=$1 AND thread_id=$2 AND tool_call_id=$3;

-- name: InsertAgentPoolCall :exec
INSERT INTO agent_worker_pool_calls(endpoint_id,thread_id,tool_call_id,pool_id,request_hash,receipt)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: InsertAgentWorkerPool :one
INSERT INTO agent_worker_pools(account_id,app_id,org_id,endpoint_id,thread_id,issued_at,issuer_org,issuer_account,
 issuer_revision,binding_id,queue_name,worker_endpoint,worker,max_workers,max_jobs,visibility_seconds,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING *;

-- name: LockAgentPool :one
SELECT * FROM agent_worker_pools WHERE id=$1 FOR UPDATE;

-- name: UpdateAgentPool :one
UPDATE agent_worker_pools SET state=$2,max_workers=$3,next_check_at=clock_timestamp()
 WHERE id=$1 RETURNING *;

-- name: AgentPoolProgress :one
SELECT count(*)::int AS started,
 count(*) FILTER (WHERE status='active')::int AS active,
 count(*) FILTER (WHERE status='completed')::int AS completed,
 count(*) FILTER (WHERE status='expired')::int AS expired,
 count(*) FILTER (WHERE status='cancelled')::int AS cancelled,
 count(*) FILTER (WHERE status='retried')::int AS retried,
 count(*) FILTER (WHERE status='dead_letter')::int AS dead_letter,
 coalesce(array_agg(thread_id ORDER BY thread_id) FILTER (WHERE status='active'),'{}')::text[] AS active_threads,
 EXISTS (SELECT 1 FROM agent_eligible_pools e WHERE e.id=sqlc.arg(pool_id)::uuid)::boolean AS eligible
FROM agent_pool_attempts WHERE pool_id=sqlc.arg(pool_id)::uuid;

-- name: ClaimDueAgentPools :many
UPDATE agent_worker_pools p SET next_check_at=clock_timestamp()+interval '5 seconds'
 WHERE p.id IN (
   SELECT a.id FROM agent_worker_pools a JOIN agent_eligible_pools e ON e.id=a.id
   WHERE a.state='active' AND a.expires_at>statement_timestamp() AND a.next_check_at<=statement_timestamp()
     AND EXISTS (SELECT 1 FROM production_invocation_work i WHERE i.account_id=a.account_id AND i.app_id=a.app_id
       AND i.source='queue' AND i.state='pending' AND i.due_at<=statement_timestamp()
       AND agent_queue_payload_fits(i.payload)
       AND NOT EXISTS (SELECT 1 FROM agent_work_dependencies d WHERE d.message_id=i.id AND cardinality(d.remaining_ids)>0)
       AND (i.queue_binding_id=a.binding_id OR (i.queue_binding_id IS NULL AND i.queue_name=a.queue_name AND i.work_policy_name IS NULL))
       AND NOT i.quota_reserved AND (i.deadline_at IS NULL OR i.deadline_at>statement_timestamp()))
   ORDER BY a.next_check_at,a.id LIMIT sqlc.arg(batch_size)::integer FOR UPDATE OF a SKIP LOCKED)
 RETURNING p.*;

-- name: StopAgentPoolChecks :exec
UPDATE agent_worker_pools SET next_check_at=expires_at WHERE id=$1;

-- name: InsertAgentPoolWorker :exec
INSERT INTO agent_pool_workers(claim_id,pool_id,message_id) VALUES ($1,$2,$3);

-- name: FinishAgentPoolWorker :exec
UPDATE agent_pool_workers SET outcome=$2,next_attempt_at=NULL WHERE claim_id=$1 AND outcome='active';

-- name: ClaimAgentPoolDeliveries :many
WITH due AS (
 UPDATE agent_pool_workers w SET next_attempt_at=clock_timestamp()+interval '30 seconds'
 WHERE w.claim_id IN (
   SELECT d.claim_id FROM agent_pool_workers d WHERE d.next_attempt_at<=statement_timestamp()
   ORDER BY d.next_attempt_at,d.claim_id LIMIT sqlc.arg(batch_size)::integer FOR UPDATE SKIP LOCKED)
 RETURNING w.claim_id,w.pool_id
)
SELECT a.claim_id,a.thread_id AS worker_thread,a.endpoint_id AS worker_endpoint,a.issued_at AS worker_issued,
 a.status,p.account_id,p.endpoint_id,p.thread_id,p.issued_at,p.issuer_org,p.issuer_account,p.issuer_revision,p.queue_name,
 EXISTS (SELECT 1 FROM agent_eligible_pools e WHERE e.id=p.id)::boolean AS eligible
FROM due d JOIN agent_pool_attempts a ON a.claim_id=d.claim_id JOIN agent_worker_pools p ON p.id=d.pool_id;

-- name: AckAgentPoolDelivery :exec
UPDATE agent_pool_workers SET next_attempt_at=NULL WHERE claim_id=$1;

-- name: SweepAgentWorkerPools :exec
DELETE FROM agent_worker_pools WHERE id IN (
 SELECT id FROM agent_worker_pools WHERE expires_at<sqlc.arg(cutoff)::timestamptz
 ORDER BY expires_at LIMIT 128 FOR UPDATE SKIP LOCKED);

-- ADR-20261215085200. Apply producer authority before the cursor and LIMIT.
-- name: AgentFailedWork :many
SELECT w.message_id,w.position_index,i.state,i.attempts,i.replay_generation,i.completed_at,
 (CASE WHEN convert_from(c.routing,'UTF8')::jsonb ? 'batch' THEN c.id::text ELSE '' END)::text AS batch_id,
 agent_work_failure_reason(left(i.last_error,1024),i.outcome_code,i.state)::text AS reason,
 CASE WHEN i.replay_generation>=sqlc.arg(max_replays)::bigint THEN 'replay_limit'
      WHEN i.deadline_at<=statement_timestamp() OR i.start_deadline_at<=statement_timestamp() THEN 'deadline_expired'
      WHEN i.quota_reserved OR i.work_policy_name IS NOT NULL OR i.operation_id IS NOT NULL
        OR i.outcome='uncertain' OR EXISTS (SELECT 1 FROM customer_operation_executions e WHERE e.invocation_id=i.id)
        THEN 'ineligible'
      WHEN i.state='dead_letter' AND NOT EXISTS (
        SELECT 1 FROM production_dead_letter_events d WHERE d.source='invocation' AND d.source_id=i.id
        AND d.app_id=c.app_id AND d.account_id=c.account_id AND d.replayed_at IS NULL) THEN 'ledger_unavailable'
      WHEN coalesce((convert_from(c.routing,'UTF8')::jsonb->'input_counts'->>(w.position_index-1))::integer,0)
        > (SELECT count(*) FROM agent_work_files g WHERE g.message_id=w.message_id AND g.direction='input')
        OR EXISTS (SELECT 1 FROM agent_work_files g WHERE g.message_id=w.message_id AND g.direction='input'
        AND NOT EXISTS (SELECT 1 FROM agent_ready_artifacts f WHERE f.id=g.artifact_id
         AND f.account_id=c.account_id AND f.app_id=c.app_id AND f.endpoint_id=c.endpoint_id AND f.thread_id=c.thread_id
         AND f.issuer_account=sqlc.arg(issuer_account)::text AND f.issuer_org=sqlc.arg(issuer_org)::text
         AND f.issuer_revision=sqlc.arg(issuer_revision)::bigint)) THEN 'input_unavailable'
      ELSE '' END::text AS blocked
FROM agent_queue_calls c JOIN agent_work_items w ON w.producer_id=c.id
 JOIN production_invocation_work i ON i.id=w.message_id AND i.source='queue' AND i.account_id=c.account_id
    AND i.app_id=c.app_id AND i.queue_binding_id=c.binding_id AND i.queue_name=c.queue_name
WHERE c.account_id=sqlc.arg(account_id)::uuid AND c.app_id=sqlc.arg(app_id)::uuid
 AND c.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid AND c.binding_id=sqlc.arg(binding_id)::uuid
 AND c.endpoint_id=sqlc.arg(endpoint_id)::uuid AND c.thread_id=sqlc.arg(thread_id)::text
 AND c.operation='enqueue' AND c.issued_at>sqlc.arg(revoked_before)::timestamptz
 AND c.created_at+interval '48 hours'>statement_timestamp()
 AND convert_from(c.routing,'UTF8')::jsonb->>'IssuerAccount'=sqlc.arg(issuer_account)::text
 AND convert_from(c.routing,'UTF8')::jsonb->>'IssuerOrg'=sqlc.arg(issuer_org)::text
 AND convert_from(c.routing,'UTF8')::jsonb->>'IssuerRevision'=sqlc.arg(issuer_revision)::bigint::text
 AND w.finished_at IS NULL AND i.state IN ('failed','dead_letter')
 AND (sqlc.narg(batch_id)::uuid IS NULL OR c.id=sqlc.narg(batch_id)::uuid)
 AND (sqlc.narg(message_id)::uuid IS NULL OR w.message_id=sqlc.narg(message_id)::uuid)
 AND (sqlc.narg(before_message_id)::uuid IS NULL OR w.message_id<sqlc.narg(before_message_id)::uuid)
ORDER BY w.message_id DESC LIMIT sqlc.arg(page_size)::integer;

-- name: AgentWorkFailureHistory :many
SELECT * FROM agent_work_failures
 WHERE message_id=sqlc.arg(message_id)::uuid AND (sqlc.arg(before_id)::bigint=0 OR id<sqlc.arg(before_id)::bigint)
 ORDER BY id DESC LIMIT sqlc.arg(page_size)::integer;

-- Ordinary pull retries already enter the dead-letter ledger. A terminal
-- failed job must enter it before the native generation-fenced transition.
-- name: StageFailedAgentWork :execrows
UPDATE invocations i SET state='dead_letter'
FROM production_invocation_work p
 WHERE p.id=i.id AND i.id=$1 AND i.account_id=$2 AND i.app_id=$3 AND i.queue_binding_id=$4
 AND i.replay_generation=$5 AND i.source='queue' AND i.state='failed'
 AND i.work_policy_name IS NULL AND NOT i.quota_reserved AND i.operation_id IS NULL
 AND i.outcome IS DISTINCT FROM 'uncertain'
 AND NOT EXISTS (SELECT 1 FROM customer_operation_executions e WHERE e.invocation_id=i.id);

-- name: LockAgentFailureEvent :one
-- An operator can hold the ledger row before locking an unkeyed job.
-- Refuse that race instead of waiting for a lock held in reverse order.
SELECT d.* FROM dead_letter_events d JOIN production_dead_letter_events p ON p.id=d.id
 WHERE d.source='invocation' AND d.source_id=$1 AND d.account_id=$2 AND d.app_id=$3
 AND d.replayed_at IS NULL FOR UPDATE OF d SKIP LOCKED;

-- Check all receipts before dispatch, even when the new tool isn't a queue
-- tool. Batch enqueue and pool writes have normalized operation names.
-- name: AgentWaitOwner :one
SELECT operation FROM agent_queue_calls c
 WHERE c.endpoint_id=sqlc.arg(endpoint_id) AND c.thread_id=sqlc.arg(thread_id)
 AND c.tool_call_id=sqlc.arg(tool_call_id)
UNION ALL
SELECT operation FROM agent_result_calls c
 WHERE c.endpoint_id=sqlc.arg(endpoint_id) AND c.thread_id=sqlc.arg(thread_id)
 AND c.tool_call_id=sqlc.arg(tool_call_id)
UNION ALL
SELECT 'worker_pool'::text FROM agent_worker_pool_calls c
 WHERE c.endpoint_id=sqlc.arg(endpoint_id) AND c.thread_id=sqlc.arg(thread_id)
 AND c.tool_call_id=sqlc.arg(tool_call_id)
UNION ALL
SELECT substr(d.operation,9)::text AS operation FROM agent_inbox_calls d
 WHERE d.endpoint_id=sqlc.arg(endpoint_id) AND d.reply_key=sqlc.arg(reply_key)
LIMIT 1;

-- name: SaveAgentInboxPayload :one
INSERT INTO agent_inbox_payloads(id,account_id,app_id,endpoint_id,body)
SELECT sqlc.arg(id)::uuid,e.account_id,e.app_id,e.id,sqlc.arg(body)::bytea
FROM managed_realtime_endpoints e
WHERE e.id=sqlc.arg(endpoint_id)::uuid AND e.account_id=sqlc.arg(account_id)::uuid AND e.app_id=sqlc.arg(app_id)::uuid
RETURNING id;

-- name: ReadAgentInboxPayload :one
SELECT p.body FROM agent_inbox_payloads p JOIN managed_realtime_endpoints e
 ON e.id=p.endpoint_id AND e.app_id=p.app_id AND e.account_id=p.account_id
WHERE p.id=$1 AND p.account_id=$2 AND p.app_id=$3 AND p.endpoint_id=$4
 AND p.created_at > statement_timestamp() - interval '48 hours';

-- name: SweepAgentInboxPayloads :exec
DELETE FROM agent_inbox_payloads WHERE id IN (
 SELECT id FROM agent_inbox_payloads WHERE created_at <= statement_timestamp() - interval '48 hours'
 ORDER BY created_at LIMIT 2048 FOR UPDATE SKIP LOCKED);

-- A callback and the first admission of a wait serialize on the actual
-- realtime idempotency key. Read ownership in a separate statement so its
-- READ COMMITTED snapshot includes the previous lock holder's commit.
-- name: LockAgentInboxReply :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent-inbox:' || sqlc.arg(endpoint_id)::uuid::text || ':' || sqlc.arg(reply_key)::text,0));

-- name: AgentInboxReplyExists :one
SELECT EXISTS(SELECT 1 FROM managed_realtime_channel_messages m
 WHERE m.endpoint_id=$1 AND m.channel=$2 AND (m.target_message_id=$3
 OR (m.metadata->>'thread_id'=sqlc.arg(lane)::text
 AND m.metadata->>'message_id'=sqlc.arg(message_id)::text)));

-- Ordinary IDs have an indexed exact lookup. The digest form of a long
-- or non-identifier call ID also needs to check aliases on the same thread.
-- name: AgentInboxQueueOwners :many
SELECT w.id,w.operation,w.tool_call_id FROM agent_queue_calls w
 WHERE w.endpoint_id=sqlc.arg(endpoint_id) AND w.thread_id=sqlc.arg(thread_id)
 AND (w.tool_call_id=sqlc.arg(suffix) OR sqlc.arg(digest)::boolean)
UNION ALL
SELECT w.id,w.operation,w.tool_call_id FROM agent_result_calls w
 WHERE w.endpoint_id=sqlc.arg(endpoint_id) AND w.thread_id=sqlc.arg(thread_id)
 AND (w.tool_call_id=sqlc.arg(suffix) OR sqlc.arg(digest)::boolean)
UNION ALL
SELECT w.pool_id,'worker_pool'::text,w.tool_call_id FROM agent_worker_pool_calls w
 WHERE w.endpoint_id=sqlc.arg(endpoint_id) AND w.thread_id=sqlc.arg(thread_id)
 AND (w.tool_call_id=sqlc.arg(suffix) OR sqlc.arg(digest)::boolean);

-- Record delivery in the same transaction as the inbox append. Only the
-- owner selected under the reply lock can finish the delivery. The pool id
-- alone is not unique across calls, so include its entire receipt key.
-- name: AnswerAgentQueueDelivery :one
WITH claims AS (
 UPDATE agent_queue_calls SET answered_at=clock_timestamp(),next_attempt_at=NULL
 WHERE id=sqlc.arg(owner_id)::uuid AND operation=sqlc.arg(operation)::text
 AND answered_at IS NULL RETURNING id
), results AS (
 UPDATE agent_result_calls SET answered_at=clock_timestamp(),next_attempt_at=NULL
 WHERE id=sqlc.arg(owner_id)::uuid AND operation=sqlc.arg(operation)::text
 AND answered_at IS NULL RETURNING id
), pools AS (
 UPDATE agent_worker_pool_calls SET answered_at=clock_timestamp()
 WHERE sqlc.arg(operation)::text='worker_pool' AND pool_id=sqlc.arg(owner_id)::uuid
 AND endpoint_id=sqlc.arg(endpoint_id)::uuid AND thread_id=sqlc.arg(thread_id)::text
 AND tool_call_id=sqlc.arg(tool_call_id)::text AND answered_at IS NULL RETURNING pool_id
)
SELECT EXISTS(SELECT id FROM claims UNION ALL SELECT id FROM results UNION ALL SELECT pool_id FROM pools) AS answered;

-- Before publishing the receipt, make its subscription visible in the
-- same transaction. Re-running this for a previous answer also repairs
-- registrations interrupted on a host that used a second transaction.
-- name: RegisterAgentInboxReceipt :exec
WITH receipt AS (
 SELECT * FROM agent_inbox_calls WHERE endpoint_id=sqlc.arg(endpoint_id)::uuid
 AND reply_key=sqlc.arg(reply_key)::text AND answered_at IS NOT NULL
), inputs AS (
 UPDATE agent_human_inputs i SET registered=true,
 next_attempt_at=CASE WHEN i.state='expired' THEN i.closed_at ELSE i.next_attempt_at END
 FROM receipt c WHERE c.operation='gregale_ask_human' AND i.endpoint_id=c.endpoint_id
 AND i.thread_id=sqlc.arg(thread_id)::text AND i.tool_call_id=c.tool_call_id
 AND i.account_id=c.account_id AND i.issuer_org=c.issuer_org AND i.issuer_account=c.issuer_account
 AND i.issuer_revision=c.issuer_revision AND i.issued_at=c.issued_at
 AND i.state IN ('pending','expired') AND NOT i.registered
)
UPDATE agent_resource_locks l SET registered=true FROM receipt c
 WHERE c.operation='gregale_acquire_lock' AND l.endpoint_id=c.endpoint_id
 AND l.thread_id=sqlc.arg(thread_id)::text AND l.tool_call_id=c.tool_call_id
 AND l.account_id=c.account_id AND l.issuer_org=c.issuer_org AND l.issuer_account=c.issuer_account
 AND l.issuer_revision=c.issuer_revision AND l.issued_at=c.issued_at AND NOT l.registered;

-- name: AgentInboxCall :one
SELECT * FROM agent_inbox_calls WHERE endpoint_id=$1 AND reply_key=$2;

-- name: InsertAgentInboxCall :exec
INSERT INTO agent_inbox_calls(endpoint_id,reply_key,account_id,operation,tool_call_id,request_digest,
 issued_at,issuer_org,issuer_account,issuer_revision)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);

-- Hold no connection during external work. Compare the exact deadline on
-- release so a late handler cannot release a later attempt's lease.
-- name: ClaimAgentInboxDispatch :one
UPDATE agent_inbox_calls SET dispatch_until=clock_timestamp()+sqlc.arg(lease_seconds)::int * interval '1 second'
 WHERE endpoint_id=sqlc.arg(endpoint_id) AND reply_key=sqlc.arg(reply_key) AND answered_at IS NULL
 AND (dispatch_until IS NULL OR dispatch_until<=clock_timestamp())
 RETURNING dispatch_until;

-- name: ReleaseAgentInboxDispatch :exec
UPDATE agent_inbox_calls SET dispatch_until=NULL
 WHERE endpoint_id=$1 AND reply_key=$2 AND dispatch_until=$3;

-- A publication and its terminal receipt commit together. Acknowledging a
-- transport retry must still work after the realtime history has been pruned.
-- name: AnswerAgentInboxCall :exec
UPDATE agent_inbox_calls SET answered_at=clock_timestamp(),dispatch_until=NULL
 WHERE endpoint_id=$1 AND reply_key=$2 AND answered_at IS NULL;

-- Keep authority for as long as a delivery worker can still see a callback.
-- Protect a freshly delivered result through its 48-hour resolution window.
-- name: SweepAgentInboxCalls :exec
DELETE FROM agent_inbox_calls WHERE (endpoint_id,reply_key) IN (
 SELECT c.endpoint_id,c.reply_key FROM agent_inbox_calls c
 WHERE c.created_at < statement_timestamp() - interval '32 days'
 AND c.issued_at < statement_timestamp() - interval '32 days'
 AND (c.dispatch_until IS NULL OR c.dispatch_until<=statement_timestamp())
 AND (c.answered_at IS NULL OR c.answered_at < statement_timestamp() - interval '48 hours')
 AND NOT EXISTS (SELECT 1 FROM agent_inbox_pending_callbacks p
   WHERE p.endpoint_id=c.endpoint_id AND p.tool_call_id=c.tool_call_id
   AND p.thread_id=replace(split_part(c.reply_key,':',2),'~',':'))
 AND NOT EXISTS (SELECT 1 FROM agent_github_subscriptions g
   WHERE g.endpoint_id=c.endpoint_id AND g.tool_call_id=c.tool_call_id
   AND g.thread_id=replace(split_part(c.reply_key,':',2),'~',':') AND g.expires_at > statement_timestamp())
 ORDER BY c.created_at LIMIT 2048 FOR UPDATE OF c SKIP LOCKED);

-- Older replicas didn't reserve IDs before dispatch. Legacy one-shot sleeps
-- have only wire metadata and a deterministic schedule ID, not a call link.
-- name: AgentPendingReplies :many
SELECT p.tool_call_id,p.operation,''::text AS schedule_id,NULL::timestamptz AS subscription_issued_at
 FROM agent_inbox_pending_callbacks p
 WHERE p.endpoint_id=sqlc.arg(endpoint_id)::uuid AND p.thread_id=sqlc.arg(lane)::text
 AND (p.tool_call_id=sqlc.arg(suffix)::text OR sqlc.arg(digest)::boolean)
UNION ALL
SELECT g.tool_call_id,'gregale_github_subscribe'::text,''::text,g.issued_at
 FROM agent_github_subscriptions g
 WHERE g.endpoint_id=sqlc.arg(endpoint_id)::uuid AND g.thread_id=sqlc.arg(lane)::text
 AND (g.tool_call_id=sqlc.arg(suffix)::text OR sqlc.arg(digest)::boolean)
 AND g.expires_at>statement_timestamp()
UNION ALL
SELECT ''::text,'gregale_sleep'::text,s.schedule_id,NULL::timestamptz FROM managed_realtime_schedules s
 WHERE s.endpoint_id=sqlc.arg(endpoint_id)::uuid AND s.channel=sqlc.arg(channel)::text
 AND s.status IN ('pending','paused') AND s.schedule_id LIKE 'agent-sleep-%'
 AND s.metadata->>'thread_id'=sqlc.arg(lane)::text AND s.metadata->>'message_id'=sqlc.arg(message_id)::text;

-- name: RecordAgentMissionJobs :exec
-- ADR-20261218143724 slice 1b: a mission member's enqueue names its jobs on
-- its reservation in the transaction that makes them claimable, so a worker
-- that claims one at once still joins the mission.
UPDATE agent_mission_work SET refs = sqlc.arg(refs)::text[]
WHERE id = sqlc.arg(id)::uuid AND endpoint_id = sqlc.arg(endpoint_id)::uuid AND thread_id = sqlc.arg(thread_id)::text
    AND kind = 'job' AND state = 'reserved';
