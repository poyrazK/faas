# `deploy/ansible/` — host bootstrap

`bootstrap.yml` is the only production host bootstrap playbook. It has
separate control-plane and compute-only plays and refuses a single-box role.

Platform logs (ADR-20261023124955 §2, amending ADR-143) are part of
`bootstrap.yml`:

- Loki runs on the control plane, with its chunks in an object-storage bucket.
- A journal shipper runs on every control-plane and compute host: Grafana
  Alloy (ADR-20261023185953), or Promtail with `faas_obs_log_shipper:
  promtail` for one release as the rollback.
- Both are off until the operator variables set `faas_obs_logs_enabled: true`
  and `faas_obs_loki_address`, the control plane's private address that the
  compute nodes reach.
- The Loki and shipper URLs, Prometheus's Loki meta-monitoring target and
  Grafana's Loki datasource are all derived from those two variables and
  `faas_obs_loki_server_name`, the name in the Loki server certificate.

`docs/ops/logs.md` lists the bucket, credential and TLS files to provision
first. `site.yml` keeps the restore-drill and TLS-drill conveniences only.

The log pipeline's mTLS leaves come from the fleet CA: the
`platform_logs_pki` role issues them as `pkg/pki` feature leaves, and
`pki_renew.yml` renews them. Grafana reads its client leaf with `$__file{}`.

## What it does

In order (each role is independent and verifies its own preconditions):

| Role | Spec § | What it touches | Idempotent because |
|---|---|---|---|
| `compute_admission` | §4.4 / §11 | compute env, `/dev/kvm`, release manifest | fail-closed assertions before provisioning |
| `cgroups_v2` | §11 | asserts kernel cmdline | verify-only |
| `grub` | §11 | `/etc/default/grub`, sysctl | `creates:` sentinel, regex match |
| `storage` | §8 | provider-neutral `/srv/fc` filesystem and directory contract | reuses valid mounts; initializes only eligible blank devices |
| `lvm` | §8 | verify lv-system / lv-fc when the reference layout is selected | verify-only |
| `xfs` | §8 | dedicated fast-root mount, XFS features, `/srv/fc/jail` tmpfs | explicit device contract + `/etc/fstab` |
| `firecracker` | §4.4 | `/usr/local/bin/{firecracker,jailer}`, `/srv/fc/base/vmlinux-6.1` | content checksums + config-aware rebuild |
| `systemd_slices` | §13 | three `.slice` unit drops | `creates:` on each |
| `canary_artifact_retention` | §11 | declared validation roots, durable owner records, hourly bounded sweep, node-exporter metrics | closed path policy + live process/systemd reference proof |
| `nftables` | §7 | `/etc/nftables.conf` | managed-marker backup + `nft -c` syntax check |
| `tenant_egress_client` | ADR-372 | compute: `wg-tenant` tunnel, tenant policy routing, the node's peer file on the gateway (no-op without `egress.tenant_gateway`) | node-minted key kept, templated config, `wg syncconf` on the gateway |
| `tenant_egress_gateway` | ADR-372 | gateway host only (`tenant_egress_gateway.yml`): WireGuard, forwarding, `inet faas_tenant_gw` deny + NAT table | key checked against the manifest, `nft -c` validated table replace |
| `agent_egress_client` | ADR-20261117185346 | compute: `wg-agent` tunnel and the agent table's route, the node's slice peer file on the agent gateway (no-op without `egress.agent_gateway`); vmmd owns the policy rules | node-minted key kept, templated config, `wg syncconf` on the gateway |
| `agent_egress_gateway` | ADR-20261117185346 | agent gateway host only (`agent_egress_gateway.yml`): WireGuard, forwarding, `inet faas_agent_gw` deny + NAT to the agent addresses; may share the tenant gateway's host | key checked against the manifest, agent addresses checked on the NIC, `nft -c` validated table replace |
| `postgres` | §1 (cp slice), §4 | distro PostgreSQL major, `faas` user | apt idempotent, `creates:` on home |
| `postgres_backup` | §14 backup/restore gates | nightly tar-format basebackup + off-host push timers | systemd units, directories, and secret checks are idempotent |
| `host_hardening` | §11, ADR-143 | sshd drop-in, fail2ban, unattended security upgrades, auditd rules, kernel sysctls | templates + validated `sshd -t`; lockout guard before disabling password auth |
| `geoip` | ADR-091 D21, ADR-143 | `/var/lib/faas/geoip/dbip-country-lite.mmdb` (compute) | pinned monthly release + two SHA-256s |
| `fleet_verify` | ADR-143 | verify-only: enabled → active → dependency-aware `/readyz` → transport fallback → `gregalectl doctor` | read-only |

## Run it

```
sudo apt update && sudo apt install -y ansible git
git clone <repo> faas && cd faas
make manifest-ansible MANIFEST=/path/to/splitbox.yaml
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini bootstrap-control-plane
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini bootstrap-compute
```

Every bootstrap target first runs `ansible-preflight` against the complete
inventory. This is intentional: a role-limited run still renders the same
private endpoint map on every host, so a missing peer address must stop the
deployment before any host is changed. Run it explicitly when validating a
new provider or inventory:

```
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini ansible-preflight
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini ansible-syntax-check
```

After the operator has run `gregalectl secrets init` and enabled the units,
prove the fleet converged (every required daemon enabled, active and
answering its dependency-aware `/readyz` endpoint, then `gregalectl doctor`):

```
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini verify-fleet
```

Both standalone bootstrap plays end with the same `fleet_verify` role in
lenient mode, so a re-run after a config change fails loudly when a daemon did
not come back. `node_join.yml` defers this pre-install verification because it
stages new config and trust material before replacing the active release; its
final play restarts and verifies every compute daemon after installation.
Every unit, drop-in and config task notifies a `try-restart` handler (ADR-143):
active daemons pick the change up, disabled ones are left alone.

`node_join.yml` fingerprints the compute bootstrap plays, their referenced
roles and shared files, pinned collection requirements, and the operator
variables file (`--ansible-vars-file`, cd-compute's `COMPUTE_ANSIBLE_VARS_B64`). After a successful full convergence it
records that contract on the compute host. A later rollout skips the OS and
role convergence only when the fingerprint still matches and the KVM device,
fast-root mount, release link, runtime configuration, and enabled compute
services are all present and active. Signed release verification, installation,
manifest rendering, the node doctor, daemon restart, and readiness checks run
on every rollout. A changed bootstrap source or failed host probe falls back to
the full convergence path.

The control plane follows the same pattern from CD (ADR-580).
`cd-controlplane` runs `gregalectl deploy converge-control-plane`, which wraps
`control_plane_converge.yml` around the control-plane play, before it activates
a release. Its fingerprint also covers `ansible.cfg`, the manifest-rendered
inventory and the operator variables from the `CP_ANSIBLE_VARS_B64` environment
secret, so a variable-only change converges too. The fingerprint is recorded in
`/var/lib/faas/bootstrap/control-plane-bootstrap-contract.sha256`; delete it to
force the next rollout to converge. Keep `CP_ANSIBLE_VARS_B64` in step with any
variables you pass to a manual `make bootstrap-control-plane`.

Size `faas-cp.slice` to the control-plane host with `faas_cp_slice_memory_max`
(default `6144M`, the spec budget for the reference host) and
`faas_cp_slice_cpu_quota` (default `400%`). A host with less RAM than the
default must set a smaller value there. A cap set by hand on the host is
reverted by the next convergence.

## Configuration contract (ADR-143)

- Systemd units are generated from `pkg/daemonunitspec` into every role's
  `files/` tree; never hand-edit a `faas-*.service` — run `make generate`
  and commit. `make generate-check` gates it.
- Every `FAAS_*` a daemon reads is declared in
  `pkg/daemonunitspec/envcontract.go` with who delivers it; the rendered
  table is [`docs/ops/env-contract.md`](../../docs/ops/env-contract.md) and
  `make env-contract-check` (part of `make test`) fails on an undeclared,
  undelivered or dead variable.
- `vars/daemons.yml` is the daemon topology shared by `role_convergence`
  and `fleet_verify`; a Go test pins it to the registry.
- `make ansible-lint` runs ansible-lint at the `production` profile with
  the config in `.ansible-lint`; `make ansible-scale-check` executes
  `scale_check.yml` (not just `--syntax-check`) against the rendered
  example manifest. Both run in CI.

Before connecting to any provider, run the connection-free scale gate:

```
make manifest-scale-check
```

It renders and validates 1, 10, 100, and 1,000 compute-node topologies and
runs `scale_check.yml` in Ansible check-mode against the largest generated
inventory. The manifest contract currently supports up to 1,000
`compute-only` hosts. For fleets larger than 32 hosts, the shared private
resolver map is emitted once in `inventory/group_vars/all.yml`; host-specific
transport and routing values remain in `host_vars`.

SSH host-key checking is enabled by default. For a direct `join-node` run,
provide `--ssh-host-key-sha256` from the provider console or another trusted
out-of-band channel. The command verifies the live key and gives Ansible an
ephemeral pinned `known_hosts` file; never disable host-key verification for a
production run. The GitHub compute rollout workflow requires the same
fingerprint for legacy dispatches and obtains it from signed claims for the
declarative paths.

The workflow also requires `COMPUTE_KNOWN_HOSTS`, an operator-verified trust
set covering every stable host address in the production manifest.
`join-node` copies it into a private run directory, adds the selected provider
endpoint after fingerprint verification, and applies it to the complete-fleet
preflight. A reprovisioned peer therefore cannot inherit a stale runner key.

For a provider whose default route is public, define
`faas_private_address` in provider-owned `host_vars` or inventory variables.
It must be the stable private transport address used for host-to-host
communication; do not copy a provider IP into the manifest or daemon URLs.
The preflight rejects missing addresses, non-Linux/non-x86 hosts, and hosts
without systemd. It also caches the discovered peer map for the subsequent
role-limited bootstrap.

### Bootstrap targets (issue #911 / ADR-110)

The split-box inventory maps to two Makefile targets:

| Target | Inventory `--limit` | Hosts | When |
|---|---|---|---|
| `make bootstrap-control-plane` | `control_plane` | fsn-1 (control-plane) | split-box provisioning (PG-1) |
| `make bootstrap-compute` | `compute_nodes` | fsn-2 (compute-only) | split-box provisioning (PG-1) |

For a machine that was created outside the project (GCP, Hetzner, OVH, or
another bare-metal provider), use the provider-neutral adoption pipeline:

```text
gregalectl deploy join-node --manifest-file /secure/manifest.yaml \
  --node fsn-3 --ssh-host 203.0.113.27 \
  --ssh-host-key-sha256 SHA256:<verified-host-key-fingerprint> \
  --artifact-dir /secure/release-join-artifacts --yes
```

The standard release artifact directory must include the
`runtime-bases.env` asset generated by release CI. `join-node` validates its
seven digest-pinned runtime references (including the plain-app `minimal`
base) against the signed production manifest
and stages it as `/etc/faas/runtime-bases.env` before either compute daemon
is enabled.

For a multi-box join, include the same secret-backed `storage.env` for every
box with `--storage-env /secure/storage.env`. The join pipeline installs it
on the control plane and the adopted compute node as `root:faas 0440` and
rejects `FAAS_STORAGE_BACKEND=local` or a `snap/` local-prefix override at
both the CLI and Ansible staging boundaries. The file must set
`FAAS_STORAGE_BACKEND=oci` with an HTTPS registry, or
`FAAS_STORAGE_BACKEND=gcs` with `FAAS_GCS_BUCKET`, or
`FAAS_STORAGE_BACKEND=s3` with `FAAS_S3_BUCKET`, an HTTPS `FAAS_S3_ENDPOINT`,
`FAAS_S3_REGION` and an access key pair; credentials remain outside the
repository. GCS uses the VM's attached service account through ADC; S3 is the
choice on bare metal, where no machine identity exists. This
lets vmmd preposition snapshots into
each node's bounded read-through cache without provider-specific disk or
peer-address configuration.

It generates an ephemeral manifest inventory, runs preflight, converges the
compute role, installs the signed release while drained, applies the manifest,
and lets the controller verify and activate the database row only after
readiness. The provider-specific
boundary is only the SSH connection; see
`docs/runbooks/provider-neutral-node-join.md` for the complete contract.

There is intentionally no combined `[box]` group. A host must belong to
exactly one production role group, and `role_convergence` verifies that the
host variable, inventory group, systemd role drop-ins, and active service
set agree. The image builder uses
`deploy/packer/inventory/image-seed.ini` only while baking a role-agnostic
image; it is not a production inventory.

For a split-box fleet, derive the inventory and per-host variables from
the manifest instead of editing committed IPs:

```
make manifest-ansible MANIFEST=deploy/manifest/splitbox.yaml
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini bootstrap-compute
```

The generated `host_vars` owns `faas_box_role`, the canonical
`faas_node_name` (for example `fsn-2.faas`),
`ansible_host`, and `faas_vmmd_target_url`. The generated private endpoint
records written by the overlay role live in each host's `host_vars` for small
fleets and in shared `inventory/group_vars/all.yml` for larger fleets.
`faas_vmmd_target_url` is a node-specific
stable private endpoint such as `tcp://fsn-3.gregale.dev:50051`; the host's
vmmd server leaf carries that endpoint as an additional SAN while retaining
`vmmd.faas` as its role identity. The bootstrap's discovery play gathers one
private address per host. It maps every stable fleet name and keeps the
role aliases (`vmmd.faas` and `egress.faas`) only on the first compute host,
so `/etc/hosts` never resolves a shared alias ambiguously. Providers
whose default route is public set `faas_private_address` in provider-owned
inventory; daemon URLs and the committed manifest remain unchanged. The committed
`host_vars/faas-fsn-{1,2}.yml` files remain checked-in reference fixtures;
the manifest-generated tree is the deployment source of truth.

The generated compute variables also set `faas_gateway_target_url` to the
node's private `gatewayd-internal` listener (`tcp://<node>:8080`). The control
plane's `gatewayd-public` uses `compute_nodes.gateway_target_url` with database
discovery and keeps its API route on `127.0.0.1:8081`; adding or draining a
compute node therefore does not require changing a static first-node target.

### Bootstrap the deployment runner

The provider-neutral GitHub Actions `cd-compute` and `pki-renew` workflows run
on a trusted repository-scoped runner labelled `faas-fleet`. Put it on a
dedicated management host, not the control plane: the repository is public and
a persistent self-hosted runner executes whatever a workflow carrying its label
asks for, so it must not share a host with Postgres and the internal CA. The
host needs private reachability to every compute node (SSH) and to the fleet
database, and outbound HTTPS; it needs no cloud service account. Target it
through a `fleet_runners` inventory group:

```sh
ansible-playbook -i <inventory> deploy/ansible/fleet_runner.yml \
  -e faas_runner_hosts=fleet_runners -e faas_runner_instances=2 \
  -e '{"faas_runner_private_hosts": [{"address": "10.0.0.8", "names": ["fsn-3.example.dev"]}]}'
```

`faas_runner_instances` installs that many runner processes, so independent
rollout jobs (preparing two compute nodes) run in parallel instead of queueing
on one runner. `faas_runner_private_hosts` pins each manifest host to its
private address in a managed `/etc/hosts` block: cd-compute fails closed when a
host resolves to a public or ambiguous address, and a dedicated host does not
carry the control plane's manifest-managed aliases. `pki-renew` reaches the
issuer over SSH (`CP_HOST` + `CP_SSH_KEY`), so it no longer requires the runner
to be on the control plane. The `bootstrap-fleet-runner` Make target remains
for the single-instance control-plane layout.

The Make target obtains a short-lived repository registration token through an
authenticated `gh` installation when `FAAS_RUNNER_REGISTRATION_TOKEN` is not
already set. It passes that token to Ansible through the controller
environment only.

The role pins and verifies the upstream runner archive, installs its native
dependencies, registers the `faas-fleet` label, and starts an idempotent
systemd service under a non-root account. The token is read only from the
controller environment; it is never stored in inventory or source control.
The workflow's hosted preflight then checks the runner and required production
secrets before a deployment job is allowed to queue.

The fast-root contract is provider-neutral. Set
`fleet.hosts[].storage_device` to an absolute stable device path such as a
provider's `/dev/disk/by-id/...` name, or pass `--storage-device` to
`deploy join-node`. The `xfs` role accepts an existing XFS filesystem or,
only when `--format-storage` is explicitly supplied, a blank block device.
The `xfs` role never selects a disk by size or formats an unknown device. Every
production compute host must end with a dedicated XFS mount at
`storage.fast_root`, with `reflink=1` and `prjquota`; a root-filesystem
fallback is rejected.

The preceding `storage` role provides the provider-neutral automatic path.
When no explicit device is declared, it selects exactly one blank non-root
disk or two equally-sized blank non-root disks for a mirror. It still refuses
mounted, signed, partitioned, or ambiguous devices. An explicitly declared
blank device remains protected by the `--format-storage` /
`faas_storage_format` consent gate; an existing XFS device is reused.

### Compute artifact admission

A production compute node is not allowed to use host-local copies of the
artifacts that define a VM's execution environment. Its root-only
`/etc/faas/storage.env` must contain:

```text
FAAS_STORAGE_BACKEND=gcs
FAAS_STORAGE_LOCAL_PREFIXES=none
FAAS_REQUIRE_SHARED_ARTIFACTS=1
FAAS_STORAGE_CACHE_SERVE_STALE=0
FAAS_GCS_BUCKET=gregale-artifacts-<project-suffix>
FAAS_STORAGE_FALLBACK_BACKEND=oci
FAAS_OCI_REGISTRY=https://<registry>/<organization>
```

These policy lines are enforced by the provider-neutral join boundary, the
`compute_admission` and `compute_only_service` roles, and by the Go storage
backend at daemon startup. `none` is deliberate: leaving the variable unset
retains the legacy local `snap/`, `base/`, `kernel/`, and `layers/` routes and
is unsafe when more than one compute node can restore a deployment. The role
also requires a real deployment manifest before it accepts a compute host's
Firecracker and kernel artifacts; their SHA-256 values must match
`release.firecracker_digest` and `release.kernel_digest`.
This makes a mismatched host fail during join, while the node is still
drained, instead of failing its first customer restore.
On bare metal the same contract uses `FAAS_STORAGE_BACKEND=s3` with
`FAAS_S3_BUCKET`, `FAAS_S3_ENDPOINT=https://...`, `FAAS_S3_REGION`,
`FAAS_S3_ACCESS_KEY_ID` and `FAAS_S3_SECRET_ACCESS_KEY` in place of the GCS
lines (ADR-20261107123000).
Strict mode also requires the selected GCS or S3 bucket or HTTPS registry and rejects stale-cache fallback;
the cache may still accelerate successful remote reads, but it cannot serve a
last-known-good blob after the registry reports an error.

`/etc/faas/imaged-storage.env` is a separate `root:faas 0440` override that
contains only `FAAS_OCI_USERNAME` and `FAAS_OCI_PASSWORD`, or, on an S3 fleet,
only `FAAS_S3_ACCESS_KEY_ID` and `FAAS_S3_SECRET_ACCESS_KEY`. It is loaded after
`storage.env` by `faas-imaged` and `faas-vmmd`, so image garbage collection and
VM snapshot publication can use a package lifecycle credential without
granting delete authority to request-serving daemons. `cd-compute` verifies
that VMMD has the override wired, then proves the credential by writing,
reading, and deleting a disposable registry artifact before it accepts the
rollout.

For production compute joins, the signed release tarball also carries the
release-pinned `vmlinux`. `node_join.yml` extracts it before importing the
bootstrap playbook; the `firecracker` role copies those exact bytes into
`/srv/fc/base` and `/srv/fc/kernel` and refuses to rebuild a host-local
kernel. This keeps the kernel digest identical across GCP, Hetzner, OVH, and
other bare-metal providers. The local source build remains only for
image-seed/dev bootstrap, with deterministic build metadata.

The release workflow also publishes that same file through the configured
shared storage backend at `kernel/<firecracker_version>-<kernel_digest>`
before the node join starts (ADR-20261112030000 amendment 1). `gregalectl
artifact publish` is immutable and idempotent: it refuses to overwrite an
existing object whose SHA-256 differs from the signed `release.kernel_digest`.
It also fills the version-only alias `kernel/<firecracker_version>` when that
is empty, and keeps it when it holds an earlier release's kernel. The
firecracker role writes `FAAS_VMMD_KERNEL_DIGEST` into
`faas-vmmd.service.d/99-faas-kernel.conf`, so vmmd boots the
content-addressed key. `node_join.yml` runs `gregalectl artifact verify` with
the staged `storage.env` and manifest before bootstrap/service restart, which
both catches a missing remote artifact early and prewarms the node cache.
This is the required path for remote-only OCI mode; local `/srv/fc/kernel` is
still staged for the host contract but is not used as a hidden split-box
fallback.

The database DSNs remain in the separate root-only
`/etc/faas/compute-db.env`; the shared storage contract and registry
read credentials live in `roles/_shared/files/storage.env.example`; the
imaged lifecycle credential is supplied separately. Never commit populated
secrets to inventory.

For a split-box manifest, the generated control-plane variables also
declare the database listener address and the compute `/32` allow-list.
Provide `faas_postgres_password` through Ansible Vault (or another secret
source) before bootstrapping; the role refuses to expose PostgreSQL without
that password. The manifest's `postgresql.dsn` must use the same control-plane
mesh address, not `127.0.0.1` or a local Unix socket.

A manifest that declares `postgresql.standby` (ADR-1344 §8 warm standby) also
needs `faas_postgres_replication_password` in Vault, at least 16 characters,
visible to both the control plane and the `postgres_standby` host. Converge
the control plane first, then `make bootstrap-postgres-standby`; operations
are in `docs/runbooks/FaasPostgresStandby.md`.

## Do NOT run this on a non-bare-metal host without reading this section

The XFS `prjquota` requirement and the LVM `lv-system`/`lv-fc`
naming come from the reference host's `installimage` recipe (the
financial model ties the snapshot budget to a 2×512 GB RAID-1 layout).
The `lvm` role defaults to `faas_storage_layout=auto`: hosts with the
reference LVM volumes are validated, while provider-native disks such as
GCP persistent disks use their filesystem directly. Set
`faas_storage_layout=reference-lvm` when a fleet requires the reference
layout. The `xfs` role now fails closed when `/srv/fc` is not a dedicated
XFS mount; attach the provider's data disk and declare its stable device path
instead of allowing a root-filesystem fallback.

## After the reference node hosts the executor

Wire `self-hosted, kvm` label to the runner and the existing
`.github/workflows/ci.yml` `metal` job flips on automatically — its
`if: false` guard only stops it running on stock GitHub runners, not
when the right hardware is registered.

Verify end-to-end:

```
sudo make test-metal   # boots a hello-Firecracker VM via the pinned kernel + busybox
sudo make leakcheck    # asserts zero leaked netns / taps / jails / cgroups
```
