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

## Turn templates off

Clear `faas_execution_template_account_id` in
`deploy/ansible/group_vars/compute_nodes/code_runs.yml` and release. Runs keep
working and cold boot.
