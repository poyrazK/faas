# ADR-20261205140000 · Project registry credentials for Compose image services

- **Status:** accepted (owner decisions 2026-12-05)
- **Date:** 2026-12-05
- **Amends:**
  - ADR-062: a credential can belong to a project as well as to an app. apid is still the only writer.
  - [ADR-20261026091500](20261026091500-builder-private-base-images.md): Dockerfile builds also use the project's credentials.
  - [ADR-20261019120004](20261019120004-safe-project-source-releases.md) amendment 1: apid still gains no outbound registry access; the deploy check below runs in secretd.

## Context

Pull credentials live on apps (`gregale registry set --app`, ADR-062), and
imaged, builderd and secretd's registry proxy read only the app's row. A
Compose service's app is created by the project's first deploy, so a project
whose `image:` service names a private image cannot be given a credential
before that deploy: the first pull goes out anonymously and fails, partway
through the deploy. Deploys from a git push and new environments create apps
the same way, with nobody there to add a credential.

## Decision

### Credentials on the project

- A new table, `project_registry_credentials`, holds at most one credential
  per (project, registry host): username and a password sealed exactly as an
  app credential is (namespace `registry_creds`, the build-domain recipients).
  A project holds at most `RegistryCredentialMax` of them, the same plan limit
  an app has (Free: none).
- **Lookup.** Wherever an app's image or base image is pulled, the app's own
  credential for the host is used if it has one, else its project's. This
  covers imaged (direct and through secretd), builderd's Dockerfile builds and
  secretd's `RegistryFetch`. A credential from the project records its
  `last_used_at` on the project's row. Every environment of the project uses
  them.
- **API.** `GET`, `PUT` and `DELETE /v1/projects/{slug}/registry-credentials`
  mirror the app routes: same body, same registry host rules, same scopes and
  MFA, no password in any response, log or audit record. The CLI is
  `gregale registry list|set|rm --project SLUG`.

### Explicit input only

- `gregale deploy --docker-config PATH` on a project reads, from that Docker
  config, the credential for each registry the Compose file's `image:`
  services use (services `--local-images` uploads excluded). A registry with
  no entry there is treated as public. The credentials travel in the scan and
  apply requests (`registry_credentials`); apid accepts only hosts that an
  image service of the scan uses, at most `RegistryCredentialMax` of them.
- The scan uses them only for the check below. The apply stores them on the
  project, after the check passes and before any service is created or
  changed. They are not part of a release: an atomic release may carry them
  too.
- Without `--docker-config` nothing is read from the machine. A login in
  `~/.docker` is never uploaded unless named.

### Checking pulls before anything changes

- At plan and at apply, apid asks secretd to resolve every registry `image:`
  of the scan (at most `MaxProjectImagePins`) with the credential its pull
  would use: one from the request, else the app's, else the project's, else
  none. secretd already reaches registries for `RegistryFetch`; apid still
  does not.
- A registry that refuses the credential (401, 403) or does not serve the
  image (404) refuses the whole deploy, naming the service, image and host
  and the fix (`--docker-config` or `gregale registry set --project`). A
  registry that cannot be reached or answers otherwise does not refuse: the
  pull reports it, as before.
- apid calls secretd with a new client leaf, `apid-registry-check.faas`,
  which may call only `CheckRegistryImages`. Without a configured secretd
  target the check is skipped and the deploy proceeds as before.

## Consequences

- A project with a private image deploys on the first try, from the CLI and
  from a git push, once its credential is set.
- An app credential still wins, so existing apps keep pulling as they did.
- secretd opens project credentials for the check; its metrics count each
  check as an open (`faas_secretd_opens_total{via="registry_check"}`).
