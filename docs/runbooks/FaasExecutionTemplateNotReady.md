# FaasExecutionTemplateNotReady

Applies to `FaasExecutionTemplateNotReady` (warn, internal). A compute node's
schedd has held no ready code-run template for a configured runtime for 30
minutes (ADR-171 amendment 2). Runs of that shape still work: they cold boot
instead of restoring from the template, so they start slower. Nothing is
broken for customers.

## Signals

- `schedd_execution_template_ready{runtime}`: 1 when the last capture tick
  left a ready template on this node. Only runtimes in
  `faas_execution_template_shapes` export it.
- `schedd_execution_restore_seconds{runtime,path}`: successful restores by
  start path (`template` or `cold_boot`). Its `_count` shows how many runs
  started each way.

## Check

1. schedd's journal on the node:
   `journalctl -u faas-schedd | grep -E 'execution template'`.
   - `release unresolved`: the runtime's base, guest init or kernel pin is not
     staged yet (normal for a few minutes after a release).
   - `publication failed`: capture or the native store failed; vmmd's journal
     has the cause.
   - `template platform account unavailable`: the account in
     `faas_execution_template_account_id` is missing, not active or not on
     Scale.
2. vmmd on the node: `systemctl status faas-vmmd` and
   `journalctl -u faas-vmmd | grep -i native-snap`. vmmd refuses to start when
   it cannot open `/srv/fc/native-snap` (rc.411 took bhs-2 down this way).

## FaasExecutionNetworkedTemplateNotReady

Applies to `FaasExecutionNetworkedTemplateNotReady` (warn, internal). Runs that
name hosts never use a plain template. Theirs are captured with a network device
from `faas_execution_networked_template_shapes`, and
`schedd_execution_networked_template_ready{runtime}` is 1 when the last tick left
one ready. The node has had none for 30 minutes, so those runs cold boot; plain
runs are not affected.

Check schedd's journal as above; the failed capture logs `networked=true`. If it
cannot be fixed soon, set the shapes to `[]` and release: the capture is
otherwise tried again every minute.

## FaasExecutionTemplateUnused

Applies to `FaasExecutionTemplateUnused` (warn, internal). A node has held a
ready template for a runtime for an hour, and in that hour at least 20 runs
of that runtime cold booted and none restored from it (ADR-171 amendments 5
and 6). Runs work; they start slower than they should.

A template serves a run only when runtime, memory and ephemeral disk all
match. Runs of an uncaptured shape cold boot by design, so the usual cause is
captured shapes that match nothing customers send.

1. Compare `faas_execution_template_shapes` in
   `deploy/ansible/group_vars/compute_nodes/code_runs.yml` with what runs
   request. The default shape is 128 MB memory, 64 MB ephemeral disk
   (`api.ExecutionMemoryDefaultMB`, `api.ExecutionEphemeralDiskDefaultMB`).
2. Run receipts say how each run started: `gregale runs get <id>` shows
   `start_path` beside `limits.memory_mb` and `limits.ephemeral_disk_mb`.
3. If runs of a captured shape cold boot, the template is not being matched.
   Check schedd's journal for `execution template identity invalid`, and
   that the node has finished capturing since the last release (a release
   changes the runtime base, so older templates no longer match).

To capture another shape, add it to `faas_execution_template_shapes` and
release; each shape costs one memory file of its size per compute node.

## Turn templates off

Clear `faas_execution_template_account_id` in
`deploy/ansible/group_vars/compute_nodes/code_runs.yml` and release. Runs keep
working and cold boot.
