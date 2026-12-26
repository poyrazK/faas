# FaasSandboxSyncFailing

## Meaning

At least 5 workspace sync calls (ADR-20261218140941), and more than a tenth of
them, answered with a server error in 30 minutes. `gregale sandbox session
sync`, `gregale sandbox dev` and the SDKs' `sync` fail or retry.

Only `result="failed"` counts, a 5xx from `gatewayd-internal`. `conflict`,
`missing_chunks`, `unsupported`, `not_ready` and `refused` are ordinary
answers. `aborted` is a client that went away, or a session that stopped after
its answer had begun: a rise in `aborted` together with this alert points at
the sessions, not at clients.

Nothing is half written: a push applies all its changes or none, and the CLI
says what a pull changed before it stopped.

## Diagnose

1. Which operation, node and time, on the agent runs dashboard (Workspace sync
   failures, Workspace sync call time), or:

   ```promql
   sum by (instance, op) (increase(gateway_sandbox_sync_calls_total{job="gatewayd-internal",result="failed"}[30m]))
   ```

2. One node: check vmmd and the gateway there (`systemctl status faas-vmmd
   faas-gatewayd-internal`, then their journals). The gateway reaches a
   session through vmmd, so a vmmd restart or a full node fails every sandbox
   call, not only syncs. Try `gregale sandbox session exec <id> -- true` on a
   session of that node.
3. All nodes, one operation:
   - `manifest`: the guest could not read the tree. The manifest is each
     sync's first call, so nothing syncs.
   - `push`, `chunks_put`: the guest could not write. Look for a full
     workspace or a session short of memory.
   - `fetch`, `chunks_get`, `chunks_missing`: the guest could not read files
     or its chunk store.
4. It began with a release: compare the start with the rollout of the
   gateway, vmmd or the sandbox base image.

## Fix

Fix the cause above. Clients retry dropped transfers by themselves, and a sync
run again continues from what both sides agreed on. A session started before a
new base image keeps its old guest: start a new one to get the fix.

## Rollback

If a release caused it, roll that unit back. Sync has no switch of its own;
sessions work without it.
