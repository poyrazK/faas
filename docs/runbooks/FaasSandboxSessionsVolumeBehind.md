# FaasSandboxSessionsVolumeBehind

## Meaning

`sandbox_sessions_volume_behind` has been above zero for 15 minutes. That
many paused persistent sandbox sessions write a named volume whose newest
copy lives only on the node they paused on (their pause could not store a
version), and that node has been gone for longer than
`api.SandboxPinnedResumeWaitSec` (30 minutes).

Their resume is refused with `409 sandbox_volume_version_behind`
(ADR-20261209094558 amendment 1): Gregale never drops a session's newer writes
on its own. Each such session stays paused until one of these happens:

- the node comes back, and the next resume restores the session there with
  nothing lost;
- the owner accepts the older version
  (`gregale sandbox session resume <id> --accept-older-volume-versions`, or
  `{"accept_older_volume_versions": true}` on `POST /v1/sandboxes/{id}/resume`):
  the session boots without its memory on the newest stored version, and its
  writes since then are lost;
- the owner deletes the session.

The alert is `info`: it holds no rollout. It says customers are waiting on a
node we should bring back.

agentd computes the gauge in its named-volume sweep from
`sandbox_session_volume_attachments` (see `CountSandboxSessionsVolumeBehind`
in `pkg/state/agents/queries.sql`).

## Diagnose

Find the sessions and the node each one waits for:

```sql
SELECT s.id, s.account_id, s.node_id, a.volume_id,
       a.pause_version_missing_at, a.older_version_accepted_at
  FROM sandbox_session_volume_attachments a
  JOIN sandbox_sessions s ON s.id = a.session_id
 WHERE s.state = 'paused' AND a.mode = 'rw'
   AND a.pause_version_missing_at <= now() - interval '30 minutes'
   AND (a.older_version_accepted_at IS NULL
        OR a.older_version_accepted_at < a.pause_version_missing_at)
 ORDER BY a.pause_version_missing_at;
```

Usually every row names the same `node_id`: a compute node that went down or
was drained while those sessions were paused. Check that node's health
alerts and its schedd heartbeat.

Related metrics on agentd:

- `sandbox_resume_refusals_total{code="sandbox_volume_version_behind"}`:
  refusals agentd made when it claimed a resume. apid refuses most of them at
  request time and does not count here; the gauge is the source of truth.
- `sandbox_resumed_cold_total{reason="older_volume_accepted"}`: resumes an
  owner accepted, which booted without their capture.

## Fix

1. **Bring the node back.** Once it serves again, the sessions resume on it
   at their owner's next resume and the gauge drops at the next sweep.
2. **If the node is lost for good** (its disk is gone), those copies are gone
   too. Nothing on our side recovers them. The owners choose: accept the older
   version or delete the session. Support can point them to
   [Pause a session that writes a volume](../sandbox-checkpoints-volumes.md#pause-a-session-that-writes-a-volume).
   Never accept on an owner's behalf by writing `older_version_accepted_at`.

## Rollback

None needed: the refusal is the designed behaviour. If the alert is noisy
during a planned node retirement, silence it for that window in Alertmanager.
