# FaasSandboxVolumeDiskRefused

## Meaning

A compute node has refused volumes for lack of disk for 30 minutes
(`vmmd_sandbox_volume_refusals_total`, ADR-20261230101742). The sessions wait
in the queue and are tried again; a writer of a volume's files is sent
elsewhere. One waiting session counts once per try. Volumes of jobs and apps
count too (ADR-20270101200000): a job waits and is tried again, and an app's
wake or deployment goes to another node or is refused.

The alert is `info`: it holds no rollout, and running sessions are not touched.

## Diagnose

1. vmmd's log says which check refused:
   `journalctl -u faas-vmmd | grep -E "no disk (for the session's|left for the) volumes|read cache has no room"`.
   - `bytes promised, … budget`: the node's budget is used up.
   - `bytes free, … floor`: the disk is too full, whatever the budget says.
2. Compare `vmmd_sandbox_volume_claimed_bytes` plus
   `vmmd_volume_read_cache_used_bytes` with `vmmd_sandbox_volume_budget_bytes`
   on every node. The first is what sessions and jobs were promised, the second
   what running apps read. The scheduler passes over
   full nodes (ADR-20261231023000), so refusals mean that no node with room
   could take the session: the others lack volume disk, memory or a shape it
   needs, or it is bound to this node: its volume's copy here may hold files
   that no stored backup does.
3. For the floor, see what holds the disk: `df -h /srv/fc` and
   `du -sh /srv/fc/sandbox-volumes /srv/fc/job-volumes /srv/fc/volume-read-cache /srv/fc/cache`.
4. `vmmd_sandbox_volume_idle_bytes` is what copies of volumes no session uses
   take. vmmd removes the longest unused each minute when their disk is needed.
   `vmmd_sandbox_volume_idle_kept` counts those it could not remove: no stored
   backup is known to hold everything in them. **Do not delete these by hand:**
   each may be the only copy of a customer's files.

## Fix

- **Budget used up, disk free:** raise `sandbox_volume_node_budget_gb` in the
  operator settings. Keep budget plus `sandbox_node_min_free_disk_gb` below the
  15% of the disk the node cache leaves free. It applies without a restart.
- **Disk full:** follow [FaasLvFcUsageHigh](FaasLvFcUsageHigh.md).
- **Both nodes full with real use:** add disk. Do not lower the floor: other
  tenants' apps are on the same disk.
