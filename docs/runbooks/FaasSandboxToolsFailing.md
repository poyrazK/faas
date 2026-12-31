# FaasSandboxToolsFailing

Covers `FaasSandboxToolCallsFailing`, `FaasSandboxToolPublishesFailing` and
`FaasSandboxToolWorkerErrors`.

## Meaning

apid's sandbox tool workers (ADR-20261218142233) publish sessions as tools and
run their calls. The alerts count only failures that are ours:

- **Calls:** `start_failed`, `dispatch_failed`, `call_timeout` or
  `files_failed` on at least 3 calls and more than a tenth of them in 30
  minutes. Callers are not charged.
- **Publishes:** `clean_boot_failed`, `ready_checkpoint_failed`,
  `publish_timeout`, or `start_failed` or `dispatch_failed` (an example we could
  not run; the version's own code is `example_failed`) on at least 2 publishes and more than a fifth of them in
  an hour. Published versions keep working.
- **Worker errors:** a worker's steps have kept failing for 10 minutes before
  they could be saved, usually on the database. The version or call is retried every minute (its
  lease) until it times out.

`tool_error`, `example_failed`, `secret_found`, `secret_check_failed` and
`source_checkpoint_failed` are usually the tool's or its publisher's. `plan_limit` is the owner's own limit: their plan
refused the session, or held it in the queue until it ran out of time. The rows
below keep the underlying code (`start_failed`, `call_timeout`, ...) for those.

## Diagnose

1. The outcome, on the agent runs dashboard (Sandbox tool calls, Sandbox tool
   publishes), then the messages:

   ```sql
   SELECT error_code, error_message, count(*), max(finished_at)
     FROM sandbox_tool_calls
    WHERE state = 'failed' AND error_code <> 'tool_error'
      AND finished_at > now() - interval '1 hour'
    GROUP BY 1, 2 ORDER BY 3 DESC;

   SELECT error_code, error_message, count(*), max(created_at)
     FROM sandbox_tool_versions
    WHERE state = 'failed' AND created_at > now() - interval '3 hours'
    GROUP BY 1, 2 ORDER BY 3 DESC;
   ```

2. By code:
   - `start_failed`: the message has the session's own outcome (no capacity, a
     failed restore, a drained node). Check agentd and schedd, and the
     `sandbox_checkpoint_starts_total` and `sandbox_session_start_seconds`
     (source `tool`) panels. Slow first calls of a new version: see
     `sandbox_capture_copies_total`; `failed` nodes read the version's saved
     state from the shared store on their first calls, and schedd logs
     `sandbox capture not copied` with the reason.
   - `dispatch_failed`: apid could not reach the session through the gateway's
     sandbox routes, or stopped mid-dispatch (a restart fails the calls it was
     dispatching). A version that says `secret_check_failed` counts here when the
     session refused the check's command; apid logs `sandbox tool secret check`.
   - `call_timeout`: no session within 5 minutes, or the command was not seen
     to end. Look for a full agent pool, and at
     `sandbox_tool_call_queue_seconds`: a rising wait means apid's four call
     workers are busy or stuck.
   - `files_failed`: the workspace archive path. Check the shared store.
   - `clean_boot_failed` with "could not confirm it booted the checkpoint's
     disk without its memory": an agent-pool node runs an agentd or vmmd older
     than the feature. Finish the rollout.
   - `ready_checkpoint_failed`: the capture itself; see
     `sandbox_checkpoints_total`.
3. Worker errors: apid's journal, `process sandbox tool version` and `process
   sandbox tool call`, has the error.

## Fix

Fix the cause above; the workers go on by themselves. A failed call is not
retried for its caller, and a failed publish needs a new `gregale sandbox tool
publish`.

## Rollback

If a release caused it, roll that unit back. To stop the feature, use the off
switch in [SandboxToolsSwitchOn](SandboxToolsSwitchOn.md).
