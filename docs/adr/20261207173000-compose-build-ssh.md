# ADR-20261207173000 · Compose build.ssh from app secrets

- **Status:** accepted (owner decisions 2026-12-07)
- **Date:** 2026-12-07
- **Related:** [ADR-20261022185329](20261022185329-compose-build-secrets.md)
  (Compose build secrets); ADR-003 (builds in builder microVMs).

## Context

A Compose service's `build.ssh` forwards SSH keys to `RUN --mount=type=ssh`
steps, most often to clone a private Git dependency. The scan refused the key
with a warning, so these projects could not build on Gregale. The builder runs
on our nodes, never on the customer's machine, so a local key path or ssh-agent
socket in the Compose file means nothing there.

## Decision

### Key source: app secrets

- Each `build.ssh` id reads one app secret: `default` reads `BUILD_SSH_KEY`,
  any other id reads `BUILD_SSH_KEY_<ID>` (upper-cased, other characters `_`).
  A local path in `id=path` is ignored with a warning naming the secret.
- `DockerfileBuildOptions.SSH` carries `{id, secret}`; at most 8 ids
  (`api.DockerfileBuildSSHMax`). builderd resolves the secrets with the build
  secret path of ADR-20261022185329 (ciphertext only, opened by vmmd into the
  builder VM, and the build is cold, never from the warm builder snapshot).
- guest-init writes each key to a 0600 file on the builder's RAM-backed `/tmp`
  and passes `buildctl --ssh <id>=<file>`; BuildKit loads it into its forwarded
  agent. A missing key fails the build naming the secret to set.
- Passphrase-protected keys are refused (nothing can type the passphrase).
- Forwarding the deployer's local ssh-agent through `gregale deploy` is a
  later slice; both sources will be supported.

### Build-only secrets

`BUILD_SSH_KEY*` secrets are not projected into a running app's environment
by the default "every secret" projection or project-secret inheritance
(`api.IsBuildOnlySecretKey`). An explicit reference (`env` mapping to
`secret:BUILD_SSH_KEY`) is still delivered, because the app asked for it.

### Host keys

Gregale does not manage `known_hosts`. The Dockerfile adds host keys
(`ssh-keyscan github.com >> ~/.ssh/known_hosts` or a committed file), as it
must under `docker build` anywhere.

## Release skew

The new field is `omitempty` and part of the build options SHA the guest
acknowledges, so an older guest-init that does not know `ssh` fails the build
closed instead of building without the key. Older builderd ignores the field.

## Not in this slice

- `build.dockerfile_inline` (host-side Dockerfile readers must learn it).
- Local ssh-agent forwarding from the CLI.
