# Host kernel patch with a drained reboot

Unattended upgrades install security kernels on every host but never reboot
(`faas_hardening_unattended_reboot: false`), so a fixed kernel protects
nothing until the host boots it. `deploy/ansible/kernel_patch_reboot.yml`
does that one compute node at a time without dropping guests:

1. Skip the node if `uname -r` is already the target and no boot flag waits
   for a reboot (see [Boot flags](#boot-flags)).
2. Install `linux-image-<target>` and `linux-modules-<target>` while the node
   still serves, and refuse if a newer kernel is installed (GRUB would boot it).
3. Drain to an empty maintenance hold (`gregalectl compute-nodes drain`, up to
   10 minutes). If the drain never empties, the node is re-activated on its
   old kernel and the play stops.
4. Reboot, then require the target kernel, the Gather Data Sampling fix where
   the boot menu asks for it, cgroup v2, every enabled `faas-*`
   unit active (a oneshot passes when its last run succeeded) and
   `vmmd base-adoption-check` passing. Any failure leaves the node
   **drained** and stops the play before the next node.
5. Re-activate the node if it was active before, then start
   `faas-gatewayd-internal` and require it to stay active. It is left out of
   step 4 because apid's mTLS node verifier admits only active nodes: on a
   drained node its startup calls to apid fail with `tls: bad certificate`.
   The start is retried for up to two minutes while apid's verifier catches
   up, and the same process must still be running 75 s later. If it still
   does not start, the node is drained again and the play stops.

## Run it

Run from a host that reaches the compute nodes over SSH (the fleet runner, or
an IAP tunnel; the `fsn-*.gregale.dev` names resolve to Cloudflare, not the
hosts). Render the inventory from the `production-manifest.yaml` published
with the running release, then roll one node and check it before the next:

```bash
make manifest-ansible MANIFEST=production-manifest.yaml
cd deploy/ansible
ansible-playbook -i .generated/inventory/hosts.ini kernel_patch_reboot.yml \
  -e faas_kernel_target_release=7.0.0-1017-gcp --limit fsn-2
# check: gregalectl compute-nodes list; wake a test app placed on fsn-2
ansible-playbook -i .generated/inventory/hosts.ini kernel_patch_reboot.yml \
  -e faas_kernel_target_release=7.0.0-1017-gcp --limit fsn-3
```

The drain moves instances to the other nodes, so the rest of the fleet needs
room for them. Run it outside peak hours, and never with `--limit` covering
more than the nodes you mean to roll.

## Boot flags

The `grub` role adds `gather_data_sampling=force` on Intel hosts whose
microcode fixes Gather Data Sampling ("Downfall", CVE-2022-40982). Ubuntu's
7.0 kernel is built with that fix off, so without the flag one guest can read
vector-register data another guest left on the same core. Converging a node
only writes the boot menu; the flag needs a reboot. Check a host:

```bash
cat /sys/devices/system/cpu/vulnerabilities/gather_data_sampling
# Mitigation: Microcode   fixed
# Vulnerable              the flag is not active yet
grep -c gather_data_sampling=force /boot/grub/grub.cfg   # 0: converge the grub role first
```

To apply it, run the play with the kernel the node already runs
(`uname -r`) as `faas_kernel_target_release`, one node at a time.

The fix slows vector gather instructions (AVX2 and AVX-512), so compare
numeric workloads (video, search indexes, ML inference) before and after the
first node. To undo it, delete `/etc/default/grub.d/60-faas-gds.cfg`, run
`update-grub` and reboot; the next converge writes it again.

## The control-plane host

The play targets `compute_nodes` only. The control-plane host (`fsn-1`,
`gregale-cp`) has no peer to drain to: rebooting it stops the API, scheduling
and wakes for a few minutes. Patch it in an announced maintenance window:
`apt-get install linux-image-<target> linux-modules-<target>`, `reboot`,
then check `uname -r` and `systemctl --failed`.

## When a node stays drained

The failure message names the task that failed. Fix the host (`journalctl -b`,
`systemctl --failed`), then return it to service by hand:

```bash
gregalectl compute-nodes activate --node <node> --reason kernel_patch_reboot_done
# gatewayd-internal cannot start while the node is drained and has usually
# hit its start limit, so start it once the node is active:
# (if faas-gatewayd-internal.socket is enabled, reset-failed and start it first)
systemctl reset-failed faas-gatewayd-internal faas-gatewayd-public-edge
systemctl restart faas-gatewayd-internal faas-gatewayd-public-edge   # repeat if apid has not refreshed yet
```

A re-run skips a node that already runs the target kernel, so it does not
re-activate it for you.

## History

- 2026-11: PwnEscape (CVE-2026-99999, guest-to-host through virtio-net
  checksum metadata) is fixed in Ubuntu noble `linux-gcp-7.0`
  7.0.0-1017.19~24.04.1, so the target release is `7.0.0-1017-gcp`.
  Firecracker already strips guest offloads (ADR-20261108170000), so this
  closes the host side.
- 2026-12-19: OVH hosts (generic HWE kernel) moved to `7.0.0-44-generic`
  (noble-security). The first run left bhs-2 drained because the unit check
  required gatewayd-internal before re-activation and failed on the inactive
  oneshot `faas-secrets-audit-reload`; both fixed in the play.
