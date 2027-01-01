#!/usr/bin/env bash
# Static gate for the committed production systemd units. Live drop-ins are
# checked by the deployment runbook; this gate prevents the source of truth
# from weakening while a test-box diagnostic override is being removed.
set -euo pipefail

root="${1:-.}"
unit_root="${root}/deploy/ansible/roles"
units=(
  "control_plane_service/files/faas-apid.service"
  "control_plane_service/files/faas-schedd.service"
  "control_plane_service/files/faas-meterd.service"
  "control_plane_service/files/faas-bridged.service"
  "control_plane_service/files/faas-mcp-bridge.service"
  "gatewayd_public_service/files/faas-gatewayd-public.service"
  "gatewayd_internal_service/files/faas-gatewayd-internal.service"
  "githubd_service/files/faas-githubd.service"
  "builderd_service/files/faas-builderd.service"
  "compute_only_service/files/faas-imaged.service"
  "vmmd_service/files/faas-vmmd.service"
  "loki/templates/loki.service.j2"
  "promtail/templates/promtail.service.j2"
  "alloy/templates/alloy.service.j2"
  "serving_probe/templates/faas-serving-probe.service.j2"
  "cgroup_metrics/templates/faas-cgroup-metrics.service.j2"
  "tetragon/templates/faas-tetragon-events.service.j2"
  "notification_receiver_metrics/templates/faas-notification-receiver-metrics.service.j2"
)

required=(NoNewPrivileges=yes ProtectSystem=strict ProtectHome=yes ProtectKernelModules=yes)
errors=0

socket_units=(
  "${root}/deploy/ansible/roles/gatewayd_public_service/files/faas-gatewayd-public.socket"
  "${root}/deploy/systemd/faas-gatewayd-public.socket"
)
for socket_unit in "${socket_units[@]}"; do
  if [[ ! -f "$socket_unit" ]]; then
    echo "systemd-hardening-check: missing ${socket_unit}" >&2
    errors=$((errors + 1))
    continue
  fi
  for directive in 'ListenStream=127.0.0.1:8080' 'FileDescriptorName=public' 'Backlog=4096'; do
    if ! grep -Fqx "$directive" "$socket_unit"; then
      echo "systemd-hardening-check: ${socket_unit}: missing ${directive}" >&2
      errors=$((errors + 1))
    fi
  done
done

apid_socket_units=(
  "${root}/deploy/ansible/roles/control_plane_service/files/faas-apid.socket"
  "${root}/deploy/systemd/faas-apid.socket"
)
for socket_unit in "${apid_socket_units[@]}"; do
  if [[ ! -f "$socket_unit" ]]; then
    echo "systemd-hardening-check: missing ${socket_unit}" >&2
    errors=$((errors + 1))
    continue
  fi
  for directive in 'ListenStream=127.0.0.1:8081' 'FileDescriptorName=api' 'Backlog=4096'; do
    if ! grep -Fqx "$directive" "$socket_unit"; then
      echo "systemd-hardening-check: ${socket_unit}: missing ${directive}" >&2
      errors=$((errors + 1))
    fi
  done
done

# Durable unix listeners (docs/adr/1736-zero-downtime-daemon-restarts.md).
# Socket permissions are the authentication boundary (ADR-015): the daemons
# refuse an inherited socket that grants access to other users.
unix_socket_units=(
  "gatewayd_internal_service/files/faas-gatewayd-internal.socket|/run/faas/gatewayd-internal.sock"
  "gatewayd_internal_service/files/faas-realtimed.socket|/run/faas/realtimed.sock"
  "control_plane_service/files/faas-schedd.socket|/run/faas/schedd.sock"
)
for entry in "${unix_socket_units[@]}"; do
  rel="${entry%%|*}"
  path="${entry#*|}"
  for socket_unit in "${unit_root}/${rel}" "${root}/deploy/systemd/$(basename "$rel")"; do
    if [[ ! -f "$socket_unit" ]]; then
      echo "systemd-hardening-check: missing ${socket_unit}" >&2
      errors=$((errors + 1))
      continue
    fi
    for directive in "ListenStream=${path}" 'SocketGroup=faas' 'SocketMode=0660' 'Backlog=4096'; do
      if ! grep -Fqx "$directive" "$socket_unit"; then
        echo "systemd-hardening-check: ${socket_unit}: missing ${directive}" >&2
        errors=$((errors + 1))
      fi
    done
  done
done

caddy_dropin="${unit_root}/host_hardening/templates/90-gregale-caddy-hardening.conf.j2"
if [[ ! -f "$caddy_dropin" ]]; then
  echo "systemd-hardening-check: missing ${caddy_dropin}" >&2
  errors=$((errors + 1))
else
  caddy_required=(
    CapabilityBoundingSet=CAP_NET_BIND_SERVICE
    AmbientCapabilities=CAP_NET_BIND_SERVICE
    NoNewPrivileges=yes
    ProtectSystem=strict
    ProtectHome=yes
    PrivateDevices=yes
    ProtectKernelLogs=yes
    RestrictNamespaces=yes
    RestrictAddressFamilies=AF_UNIX\ AF_INET\ AF_INET6
  )
  for directive in "${caddy_required[@]}"; do
    if ! grep -Fqx "$directive" "$caddy_dropin"; then
      echo "systemd-hardening-check: Caddy drop-in: missing ${directive}" >&2
      errors=$((errors + 1))
    fi
  done
  if grep -Eq '(^|[[:space:]])CAP_NET_ADMIN($|[[:space:]])' "$caddy_dropin"; then
    echo "systemd-hardening-check: Caddy drop-in must not grant CAP_NET_ADMIN" >&2
    errors=$((errors + 1))
  fi
fi

for rel in "${units[@]}"; do
  file="${unit_root}/${rel}"
  if [[ ! -f "$file" ]]; then
    echo "systemd-hardening-check: missing ${file}" >&2
    errors=$((errors + 1))
    continue
  fi
  user="$(sed -nE 's/^User=(.*)$/\1/p' "$file" | head -1)"
  if [[ "$rel" != vmmd_service/files/faas-vmmd.service && ( -z "$user" || "$user" == root ) ]]; then
    echo "systemd-hardening-check: ${rel}: User must be non-root" >&2
    errors=$((errors + 1))
  fi
  # systemd refuses user names longer than 31 characters: the unit never
  # starts ("Failed to spawn 'start' task: Invalid argument"). The 34-character
  # faas-notification-receiver-metrics user failed every start on
  # gregale-cp after rc.344.
  if (( ${#user} > 31 )); then
    echo "systemd-hardening-check: ${rel}: User=${user} is ${#user} characters; systemd allows at most 31" >&2
    errors=$((errors + 1))
  fi
  unit_required=("${required[@]}")
  if [[ "$rel" != vmmd_service/files/faas-vmmd.service ]]; then
    unit_required+=(ProtectKernelTunables=yes ProtectControlGroups=yes)
  else
    # vmmd is the deliberate exception: Firecracker's jailer manages the
    # delegated per-VM cgroups and writes their kernel control files. The
    # canonical daemon spec keeps both protections disabled for that owner;
    # requiring them here would make vmmd unable to start/manage guests.
    :
  fi
  for directive in "${unit_required[@]}"; do
    if ! grep -Fqx "$directive" "$file"; then
      echo "systemd-hardening-check: ${rel}: missing ${directive}" >&2
      errors=$((errors + 1))
    fi
  done
  # A daemon that repeatedly fails during a host or dependency outage must
  # stop in a bounded state so systemd does not spin forever. Keep this on
  # the committed FaaS daemon units; the Loki/Promtail templates in this
  # list have their own role-specific restart policy.
  if [[ "$rel" == */faas-*.service ]]; then
    for directive in StartLimitIntervalSec=60s StartLimitBurst=5; do
      if ! grep -Fqx "$directive" "$file"; then
        echo "systemd-hardening-check: ${rel}: missing ${directive}" >&2
        errors=$((errors + 1))
      fi
    done
    # ADR-190: every Type=notify daemon must run under a systemd
    # watchdog so a stalled main loop is restarted, not just a dead
    # process. The daemon gates WATCHDOG=1 on pkg/wire.Liveness; the
    # abort is a failure exit, so Restart=on-failure is what turns it
    # into a restart.
    if grep -Fqx 'Type=notify' "$file"; then
      if ! grep -Eq '^WatchdogSec=[0-9]+(s|min)$' "$file"; then
        echo "systemd-hardening-check: ${rel}: Type=notify unit must set WatchdogSec=" >&2
        errors=$((errors + 1))
      fi
      if ! grep -Fqx 'Restart=on-failure' "$file"; then
        echo "systemd-hardening-check: ${rel}: watchdog units must set Restart=on-failure" >&2
        errors=$((errors + 1))
      fi
    fi
  fi
  # Every daemon must bound its own memory. The value is per-daemon (256M
  # for the small control-plane services, 4G for imaged's layer work), so
  # this is a presence check rather than an exact-line match.
  #
  # vmmd regressed here: it was the only unit without a cap, apparently
  # dropped when Delegate=yes was added out of concern the cap would also
  # bound the delegated children. It does not — firecracker VMs live under
  # faas-tenant.slice, not vmmd's cgroup. On 2026-09-03 an uncapped vmmd
  # reached 2.1 GB RSS and the shared 3 GB faas-cp.slice OOM-killed it,
  # taking the compute node out of rotation. This check is the tripwire.
  if ! grep -Eq '^MemoryMax=' "$file"; then
    echo "systemd-hardening-check: ${rel}: missing MemoryMax= (an unbounded daemon can OOM its whole slice)" >&2
    errors=$((errors + 1))
  fi
  # vmmd and schedd deliberately share the host mount namespace so their
  # /run/faas sockets remain visible across daemon namespaces. All other
  # production daemons must have a private temporary directory.
  if [[ "$rel" != vmmd_service/files/faas-vmmd.service && "$rel" != control_plane_service/files/faas-schedd.service ]] && ! grep -Fqx 'PrivateTmp=yes' "$file"; then
    echo "systemd-hardening-check: ${rel}: missing PrivateTmp=yes" >&2
    errors=$((errors + 1))
  fi
  # vmmd is the root component and writes its explicitly-whitelisted secret
  # paths under /etc/faas; its unit documents that exception.
  if [[ "$rel" != vmmd_service/files/faas-vmmd.service ]] && ! grep -Fqx 'ReadOnlyPaths=/etc/faas' "$file"; then
    echo "systemd-hardening-check: ${rel}: missing ReadOnlyPaths=/etc/faas" >&2
    errors=$((errors + 1))
  fi
  if grep -Eiq '(^|[[:space:]])(FAAS_[A-Z0-9_]*DEBUG|FAAS_[A-Z0-9_]*DIAGNOSTIC|GODEBUG|LOG_LEVEL=debug)=' "$file"; then
    echo "systemd-hardening-check: ${rel}: diagnostic/debug environment is not release-safe" >&2
    errors=$((errors + 1))
  fi
done

# imaged performs bounded OCI download, extraction, validation, and scanning
# before Type=notify readiness, agent drives included (about 26 minutes on the
# rc.415 roll), so both generated unit copies must override systemd's
# 90-second default with the same 45-minute ceiling.
for rel in \
  "deploy/ansible/roles/compute_only_service/files/faas-imaged.service" \
  "deploy/systemd/faas-imaged.service"; do
  file="${root}/${rel}"
  if [[ -f "$file" ]] && ! grep -Fqx 'TimeoutStartSec=45min' "$file"; then
    echo "systemd-hardening-check: ${rel}: imaged startup timeout must match the 45-minute readiness ceiling" >&2
    errors=$((errors + 1))
  fi
  # The assertion is a FLOOR, not an exact line. imaged must retain these
  # capabilities, and it legitimately needs more: CAP_FOWNER was added so the
  # Grype scan path can chmod a base ext4 that debugfs re-owned to root via
  # CAP_CHOWN. Matching the whole line pinned a ceiling too, so adding a
  # required capability failed this gate. cap_sys_admin stays denied below so
  # relaxing the match cannot weaken the ADR-075 tripwire.
  if [[ -f "$file" ]]; then
    ambient="$(grep -m1 '^AmbientCapabilities=' "$file" || true)"
    for cap in CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER; do
      if [[ "$ambient" != *"$cap"* ]]; then
        echo "systemd-hardening-check: ${rel}: imaged must retain ${cap} for customer-owned OCI trees and base scanning" >&2
        errors=$((errors + 1))
      fi
    done
    if printf '%s' "$ambient" | tr 'A-Z' 'a-z' | grep -q 'cap_sys_admin'; then
      echo "systemd-hardening-check: ${rel}: imaged must NOT hold cap_sys_admin (ADR-075; vmmd is the only mount owner)" >&2
      errors=$((errors + 1))
    fi
  fi
done

# Split-box hosts use a remote PostgreSQL instance for compute daemons, so a
# blanket Requires=postgresql.service would make those units fail on hosts
# that intentionally do not run a local database. Control-plane daemons are
# different: the postgres role owns the local aggregate target and these
# units must wait for it before opening their pools.
has_directive_value() {
  local file="$1" directive="$2" wanted="$3"
  awk -v directive="$directive" -v wanted="$wanted" '
    index($0, directive "=") == 1 {
      value = substr($0, length(directive) + 2)
      count = split(value, fields, /[[:space:]]+/)
      for (i = 1; i <= count; i++) {
        if (fields[i] == wanted) {
          found = 1
        }
      }
    }
    END { exit(found ? 0 : 1) }
  ' "$file"
}

control_plane_db_units=(
	"deploy/ansible/roles/control_plane_service/files/faas-apid.service"
	"deploy/ansible/roles/control_plane_service/files/faas-meterd.service"
	"deploy/ansible/roles/control_plane_service/files/faas-mcp-bridge.service"
	"deploy/ansible/roles/gatewayd_public_service/files/faas-gatewayd-public.service"
	"deploy/ansible/roles/githubd_service/files/faas-githubd.service"
	"deploy/systemd/faas-apid.service"
	"deploy/systemd/faas-gatewayd-public.service"
)

for rel in "${control_plane_db_units[@]}"; do
  file="${root}/${rel}"
  if [[ ! -f "$file" ]]; then
    echo "systemd-hardening-check: missing ${file}" >&2
    errors=$((errors + 1))
    continue
  fi
  if ! has_directive_value "$file" After postgresql.service; then
    echo "systemd-hardening-check: ${rel}: database daemon must start after postgresql.service" >&2
    errors=$((errors + 1))
  fi
  if ! has_directive_value "$file" Requires postgresql.service; then
    echo "systemd-hardening-check: ${rel}: database daemon must require postgresql.service" >&2
    errors=$((errors + 1))
  fi
done

# schedd is shared by the control plane and every compute node in M9. Keep
# the ordering hint for the control-plane boot, but do not make the unit
# require a local PostgreSQL service: compute hosts load DATABASE_URL from
# compute-db.env and intentionally have no postgresql.service.
shared_schedd_units=(
  "deploy/ansible/roles/control_plane_service/files/faas-schedd.service"
  "deploy/systemd/faas-schedd.service"
)
for rel in "${shared_schedd_units[@]}"; do
  file="${root}/${rel}"
  if [[ ! -f "$file" ]]; then
    echo "systemd-hardening-check: missing ${file}" >&2
    errors=$((errors + 1))
    continue
  fi
  if ! has_directive_value "$file" After postgresql.service; then
    echo "systemd-hardening-check: ${rel}: shared schedd must retain postgresql.service ordering" >&2
    errors=$((errors + 1))
  fi
  if has_directive_value "$file" Requires postgresql.service; then
    echo "systemd-hardening-check: ${rel}: shared schedd must not require a local postgresql.service" >&2
    errors=$((errors + 1))
  fi
done

# The compute-only role deliberately installs its own schedd unit. It shares
# the binary and hardening contract with the control-plane unit but must not
# inherit the control-plane PostgreSQL ordering from a copied image.
compute_schedd_unit="${root}/deploy/ansible/roles/compute_only_service/files/faas-schedd.service"
compute_schedd_tasks="${root}/deploy/ansible/roles/compute_only_service/tasks/main.yml"
if [[ ! -f "$compute_schedd_unit" ]]; then
  echo "systemd-hardening-check: missing ${compute_schedd_unit}" >&2
  errors=$((errors + 1))
else
  if has_directive_value "$compute_schedd_unit" After postgresql.service; then
    echo "systemd-hardening-check: compute-only schedd must not order after postgresql.service" >&2
    errors=$((errors + 1))
  fi
  if grep -Eq '^Requires=.*postgresql\.service' "$compute_schedd_unit"; then
    echo "systemd-hardening-check: compute-only schedd must not require postgresql.service" >&2
    errors=$((errors + 1))
  fi
fi
if [[ ! -f "$compute_schedd_tasks" ]] || ! grep -Fqx '    src: faas-schedd.service' <(sed -n '/install node-local schedd unit/,/dest: \/etc\/systemd\/system\/faas-schedd.service/p' "$compute_schedd_tasks"); then
  echo "systemd-hardening-check: compute-only role must install its remote-DB schedd unit" >&2
  errors=$((errors + 1))
fi

# The compute-only role is deliberately remote-DB capable. This tripwire
# prevents a future copy/paste of the control-plane dependency from making a
# split-box node depend on a PostgreSQL service that is not installed there.
compute_only_units=(
  "deploy/ansible/roles/builderd_service/files/faas-builderd.service"
  "deploy/ansible/roles/compute_only_service/files/faas-imaged.service"
  "deploy/ansible/roles/gatewayd_internal_service/files/faas-gatewayd-internal.service"
  "deploy/ansible/roles/vmmd_service/files/faas-vmmd.service"
  "deploy/systemd/faas-builderd.service"
  "deploy/systemd/faas-imaged.service"
  "deploy/systemd/faas-gatewayd-internal.service"
  "deploy/systemd/faas-vmmd.service"
)

for rel in "${compute_only_units[@]}"; do
  file="${root}/${rel}"
  if [[ ! -f "$file" ]]; then
    echo "systemd-hardening-check: missing ${file}" >&2
    errors=$((errors + 1))
    continue
  fi
  if has_directive_value "$file" Requires postgresql.service; then
    echo "systemd-hardening-check: ${rel}: compute-only daemon must not require a local postgresql.service" >&2
    errors=$((errors + 1))
  fi
done

if (( errors > 0 )); then
  echo "systemd-hardening-check: FAIL (${errors} finding(s))" >&2
  exit 1
fi
echo "systemd-hardening-check: OK (${#units[@]} production units)"
