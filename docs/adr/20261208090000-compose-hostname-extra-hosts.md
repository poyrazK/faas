# ADR-20261208090000 · Compose hostname and extra_hosts in the guest

- **Status:** accepted (owner, 2026-12-08: "1" from the Docker capabilities list)
- **Date:** 2026-12-08
- **Related:** [ADR-20261025111339](20261025111339-guest-container-runtime-parity.md)
  (container-like guest environment), ADR-009 (identical inner network world),
  [ADR-20261206120000](20261206120000-compose-configs-as-files.md) (Compose configs).

## Context

`hostname` and `extra_hosts` are common in Compose files: a fixed name a
process logs or registers under, and names for partner or legacy hosts that
are not in public DNS. The scan refused both ("guest networking is managed
by the platform"). guest-init already names every guest (`gregale`) and adds
`localhost` and the hostname to `/etc/hosts` (ADR-20261025111339).

## Decision

- The scan reads `hostname` (an RFC 1123 name, at most 64 characters) and
  `extra_hosts` (list `host:ip` / `host=ip`, bracketed IPv6, or a mapping to
  one address or a list; at most 64 entries, `api.ExtraHostsMax`). Both are
  interpolated like other service keys.
- `host-gateway` is left out with a warning: a guest has no host machine to
  reach, and the platform's hosts are not tenant-reachable.
- They travel as the app's `ProjectHostname` / `ProjectExtraHosts`, into the
  guest manifest (`AppManifest.Hostname` / `ExtraHosts`, `omitempty`) and the
  plan (`PlanWorkload`), so deployment checks see them. A change is a new
  deployment; it is a manifest change, not layer content, so a reused layer
  gets its manifest patched.
- guest-init applies them after reading `/etc/faas/app.json`, before the app
  starts: `sethostname`, the hostname on the guest address in `/etc/hosts`,
  then one line per entry after the image's lines. A cold boot does this
  before the snapshot, so every restored instance has them; every instance of
  an app shares the hostname, as it shares every other guest state (ADR-009).
- Names only resolve. Egress policy is unchanged: private, link-local and
  metadata ranges stay blocked whatever a name maps to.

`domainname`, `dns`, `dns_search`, `dns_opt` and `mac_address` stay refused.

## Release skew

The manifest decoder ignores unknown keys, so an older guest-init boots the
app without the hostname and entries (the scan's previous behaviour, minus
the warning); the next deploy after the runtime release applies them.
