# ADR-20261224110000 · An agent run whose machine is lost starts again

- **Status:** proposed
- **Date:** 2026-12-24
- **Amends:** ADR-20261027090010 §4 and §5 (`running` as the at-most-once fence)
- **Extends:** ADR-20261222121500 (timeline), ADR-20261027090016 amendment 5 (which calls act)

## Context

A run that loses its machine fails for a reason that is not the agent's: a node
dies, or a release restarts schedd or agentd. It ends as `transport_failed` or
`lease_lost`, and its owner must notice and start it again. ADR-20261027090010 made
`running` an at-most-once fence because nobody could tell whether the run had
already done something that must not happen twice. It reserved `attempt` for a rerun.

Since then every way out of a run's VM goes through outboundd: the VM has no
network, each request is checked against the run's lease, and tool calls are counted
before they run. So Gregale now knows whether a run acted.

## Decision

1. **A lost run starts again as its next attempt**, at most `AgentRunAttemptsMax`
   (2) in all, when its stream or its lease is lost and:
   - it has not acted outside its VM;
   - nobody asked to cancel it;
   - it has not used its whole timeout, because a hung run looks the same to agentd as
     a lost machine;
   - for a workflow step, a whole attempt still fits before the step stops waiting.

   Any other lost run fails as before. A run that ended by itself, timed out or ran
   out of memory is never restarted; `continue_from` picks those up.
2. **Only calls known to read are safe.** `safe_tool_calls` counts the calls that
   could only read, by the taint rule's list, or that never ran. A run may restart only
   if it equals `tool_calls`. A tool that the list does not know, one the policy names
   sensitive, a connection's tool not marked read-only, and a browser session that accepts
   every dialog all count as acting. An
   outboundd that predates this raises only `tool_calls`, so its runs do not restart.
3. **Model calls can act too.** A provider can call an MCP server itself, run a
   stored prompt with its own tools, or change what the account keeps there. outboundd
   sets `acted_at` before it forwards such a call, or any it cannot read: a batch, a
   realtime session, an unmetered endpoint, or a body too large to buffer. If it cannot
   record that, it refuses the call. The same goes for calls that change what the
   account keeps at the provider (files, conversations, cancellations) and calls that
   use Gemini's cached content, which can hold tools.
4. **The lost attempt cannot act afterwards.** Counting a call and marking a model
   call lock the run's row and need its current lease. The restart takes the
   same lock, then reads the ledger. So the restart sees the call, or the call is
   refused, also when an approval arrives after the restart.
5. **The next attempt starts clean, on the same run.** It keeps the run's ID, inputs,
   place in the queue, model spend, tool budget and taint, and gets its full timeout
   again. It waits `AgentRunRestartDelaySec` (30 s) first, so that its last
   attempt does not meet the same outage. Its VM has its own name, so a VM still being torn down cannot collide with
   it. schedd puts it on another agent node than the one it was lost on, if one has room.
   Sessions and approvals that the lost attempt left open are closed, and its measured
   memory is dropped, so it is not billed. Billing meters a run once, after it has ended.
   A run sent while its node's vmmd restarts waits up to 15 s for it, so that a release
   of vmmd does not use up the one restart before any VM booted.
6. **Its owner can see it.** The timeline gets a `queued` event with `attempt` and
   `reason`, and the run's `attempt` becomes 2. `agent_run.finished`, deliveries and a
   waiting workflow step happen once, when the run is over.

## Rollout

Release outboundd, schedd and agentd first, then set `FAAS_AGENTD_RUN_RESTARTS=1`
(`faas_agentd_run_restarts`).
An outboundd that predates this does not mark model calls or check the lease when it
counts a call. Before rolling outboundd back past it, unset the switch.
`agent_run_restarts_total{reason}` counts restarts.

## Consequences

- The first attempt's work is done again, and its model calls are paid twice. The
  run's spend cap covers both attempts, so a run lost late can reach it.
- A page fetched twice is requested twice. A site that changes something on a GET
  sees that twice.
- A lost agentd is noticed when the lease ends, up to `FAAS_AGENTD_LEASE_TTL` (30 s)
  later.
- An agent that works only in its own checkout can restart. One that has run commands
  in a Gregale sandbox cannot, although most such commands would be safe to repeat.

- The VM of a run that lost its vmmd is killed when the next vmmd starts, with restart
  adoption (ADR-20261017) on or off, and its jail and cgroup are removed. No orphan
  sweep would take it: an agent run has no instance row, and its journal record
  protects it. Without adoption its slot stays quarantined until the restart after that.
  A sandbox session's VM is ended the same way when adoption is off
  (ADR-20261122132055).

## Rejected

- **Restart whatever it did.** A second pull request, message or payment is worse
  than a failed run.
- **Resume from files saved during the run.** It would lose less work, but needs saves
  while the harness writes, and a node loss still loses what came after the last one. It
  can be added on the same attempts.
- **A new run for the retry.** Callers would have to follow a link to the result, and
  webhooks and workflow steps would see a failure first.
