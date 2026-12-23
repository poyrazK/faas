# ADR-20261209114649 · Build-only secrets

- **Status:** accepted (owner, 2026-12-09: "1" from the Docker capabilities
  list; stored and flagged build-only; flipping an existing secret warns and
  applies on the next start, it does not block)
- **Date:** 2026-12-09
- **Related:** [ADR-20261024140000](20261024140000-build-secrets-resolve-like-the-runtime.md)
  (Compose `build.secrets` read what the app reads at runtime), ADR-462
  (release-only managed migration credentials), the secret classes of
  2026-09-28 (`persistent`, `ephemeral`).

## Context

A Compose `build.secrets` entry and a `build.ssh` key read an ordinary app
secret, so a token a build needs (`NPM_TOKEN`, a deploy key) also sits in the
running app's environment. Docker keeps build secrets out of the container;
on Gregale the app receives them, which widens what a compromised app leaks
and is the first question users moving private-registry builds ask.

App secrets already carry a class that every copy path keeps: clones,
promotions, config revisions and guards, version history and rekeying all copy
`secret_class`. One delivery policy, `state.SelectAppSecretsForDelivery`,
decides what reaches a workload, and it already withholds one kind of secret
from serving processes (managed PostgreSQL migration credentials).

## Decision

1. **A third secret class, `build`.** `gregale env set NPM_TOKEN=… --build-only`
   (or `--class build`, or `secret_class: "build"` on the API) stores a secret
   that builds read and no workload receives. It is sealed, versioned, listed,
   rotated, imported and audited like any other secret; only delivery differs.
   The class is a property of the stored secret, so clones and promotions keep
   it.
2. **Delivery skips it, without failing.** `SelectAppSecretsForDelivery` leaves
   build-class rows out for serving processes, sidecars and release tasks. A
   deployment grant or environment reference that names one is withheld, not
   refused: schedd's wake drops the reference and vmmd's live projection does
   not count it as missing. Flagging a referenced secret build-only therefore
   never breaks a wake.
3. **Builds read it by name.** `ResolveRuntimeSecretSources` (builderd's
   `build.secrets` and `build.ssh` lookup) resolves a build-only secret by its
   own key even when the deployment's explicit grants name other secrets, since
   a build-only secret is no serving grant. Release-only credentials stay
   refused to builds.
4. **Flipping applies on the next start.** Setting a secret invalidates the
   app's snapshots, as every secret change does, so cold boots and new
   snapshots go without it at once; running instances keep the value until
   they restart (the next cold wake, a deploy or `--restart`). The CLI warns
   with the keys that the app received before the change, and never blocks.
5. **Release snapshots.** Project release secret capture and environment
   promotion keep accepting only persistent secrets, as for ephemeral ones; a
   build-only secret makes them fail with that reason. Widening them is left
   for when someone needs it.
6. **Schema.** `app_secrets`, `app_config_guard_secrets` and
   `app_secret_versions` checks widen to `('persistent','ephemeral','build')`,
   replaced online (`NOT VALID`, validate, drop the old check). Rolling the
   migration back refuses while a build-only secret exists.
7. **Runtime freshness** (added 2026-12-23). A wake records the secrets it
   delivered, and a snapshot is kept only while that record matches what the
   app should receive. The check leaves build-only secrets out, and reads an
   environment reference that names one as a suppressed key, because the wake
   leaves that key unset. Before this the PostgreSQL check counted them as
   missing: every new snapshot of such an app was discarded and its deploy
   never finished.

## Consequences

- A build token no longer has to live in the running app's environment.
- Release N-1 schedd or vmmd, which predates the class, still delivers a
  build-only secret until the control plane and nodes update. The deploy order
  (data, control plane, node) bounds that window; the value was the app's to
  read before it was flagged.
- Project environment (inherited) secrets and secret groups have no build-only
  flag yet; a build reads those as the app does.

## Alternatives

- **A separate build-secret store.** Clean separation, but a second
  set/list/rotate/import surface, and a token used both at build and run time
  would be stored twice.
- **Per-reference opt-out in Compose (`x-gregale` on the secret).** Keeps the
  stored secret shared, but the flag lives in source, any other reference still
  delivers it, and GitHub-push builds would need the file to say so.
- **A new boolean column.** Would have to be threaded through every copy path
  that already carries `secret_class`.
