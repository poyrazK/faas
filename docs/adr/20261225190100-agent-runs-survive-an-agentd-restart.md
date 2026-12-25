# Agent runs survive an agentd restart

Date: 2026-12-25
Status: Proposed (owner asked for it 2026-12-25)
Amends: ADR-20261027090010 (agent runs, §4 leases and §6 the run stream)

## Context

A run's VM lives as long as agentd's `RunAgent` stream to schedd. Every agentd
restart, so every release, ends the runs in flight: schedd stops the VM, the
lease expires, and the run fails with `lease_lost`. A run may be an hour old and
have spent its model budget. It starts again only when it did nothing outside its
VM (ADR-20261224110000), and then from the beginning.

## Decision

An agentd that stops hands its running runs to the next one. The VM keeps
running, and nothing is run twice.

1. agentd sends `detach`. schedd pauses the run's events after those it already
   sent, and answers `detached`. The guest's output waits, so none is lost.
2. agentd sends `hand_over` with a JSON note of at most
   `AgentRunHandoverStateMaxBytes`: the log so far, output not yet on the
   timeline, and what the run's end needs, such as a conversation's reply.
   schedd keeps the note, does not read it, and ends the stream without an
   error.
3. agentd clears the run's `lease_owner` and gives the lease
   `AgentRunHandoverSec`. The run stays `running`.
4. A replica looks for such runs every 2 seconds. It takes the lease, opens
   `RunAgent` with `attach`, gets the note back and goes on.

**The lease token does not change.** The run's model and tool calls are fenced
on it, and the relay in the VM's node was given it at the start. The token is
also what `attach` must present. The lease stays valid between two agentds, so
the agent's calls keep working while none is attached.

**What ends a run.** A stream that breaks without a completed hand-over stops
the run, as before. A run handed over that nobody attaches to in
`AgentRunHandoverSec` is stopped by schedd, and its lease expires at the same
time. When schedd restarted too, it answers `NOT_FOUND`: the machine is lost, and
the run starts again or fails at once with `transport_failed` (ADR-20261224110000).

**What is not handed over.** A run schedd has not placed yet goes back to the
queue, as before. A run that already sends its workspace or its result ignores
`detach`; agentd waits for it to end. All of it takes at most
`AgentRunHandoverDrainSec`; then agentd stops as before.

Adopted runs take no claim slot. For a moment a replica may drive more runs than
`FAAS_AGENTD_CONCURRENCY`, by at most what the last one had.

## Not covered

- A crash or `SIGKILL` of agentd: there is no one to hand the run over.
- A restart of schedd or vmmd: the VM's stream ends with them.

Both are left to ADR-20261224110000.

## Rollout

`FAAS_AGENTD_RUN_HANDOVER` (`faas_agentd_run_handover`, off). schedd first: an
older one ignores `detach`, and agentd then waits `AgentRunHandoverDrainSec`
before it stops. Adopting needs no switch, so turning the switch off loses no
run already handed over. There is no migration.

`agent_run_handovers_total` counts runs by result: `left`, `adopted` or `lost`.
After a release, `adopted` should have grown as much as `left`.
