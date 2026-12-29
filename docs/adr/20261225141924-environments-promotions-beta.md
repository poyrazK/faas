# ADR-20261225141924: Environments and promotions join beta

- **Status:** accepted 2026-12-29 (owner decision 2026-12-25 on the scope;
  `TestEnvironmentPromotion` passed on production on the owner's account with a
  database on rc.423 and on the Hobby fixture on rc.425; `environment_promotions`
  is on for Hobby, Pro and Scale since 2026-12-29)
- **Date:** 2026-12-25
- **Amends:** the tier of `environments` and `environment-promotions`
  (ADR-20261023115741)
- **Related:** ADR-20261224221500 (promotion hardening), ADR-20261031193635
  (environment branches, already beta), ADR-590 (full clones)

## Context

A customer asks for one path: create staging from production, release to it,
promote the tested build, go back if it was wrong. That path crosses four
preview capabilities, and the catalog drew the lines between them by feature
history rather than by use:

- `gregale env create`, a plain copy, was listed under full clones, which no
  account can use.
- `GET .../environments/{environment}/releases` was owned by release sets.
  `gregale environment delete` without `--yes` reads it, so outside the owner's
  account the command failed instead of listing what a delete destroys.
- The help of `environments` listed release sets, GitOps, qualification and
  the promotion flags that need a release set to every account.

No production journey covered the path, and the owner's account, where the
journeys run, has every capability on and hides such gaps.

## Decision

1. **Beta is the direct path.** `environments` covers named environments,
   their variables, secrets and settings, plain copies (`environment create
   --from`) and deletion. `environment-promotions` covers preview, promote,
   status, history and rollback between two environments without release sets.
2. **The rest stays in preview:** full clones, release sets and the promotion
   modes that need one (`--sync-config`, `--verify`, `--migrate`, `--workers`,
   production secret changes), qualification, and GitOps.
3. **Ownership follows use.** The `/releases` inventory and `env create`
   belong to `environments`, qualifications to `environment-release-sets`, and
   promotion attempts to `environment-promotions`. The CLI commands and flags
   of a preview capability name it, so an account without it does not see
   them.
4. **Plans.** Named environments and promotions start at Hobby.
   `environments` lists Free because Free has one 24-hour environment branch,
   whose routes and settings it owns; creating a permanent environment on Free
   answers `402 plan_feature_gated`. No limit changes.
5. **The gate is a production journey**, `TestEnvironmentPromotion`, run on the
   owner's account and on a Hobby fixture, which sees only what customers see.
6. **An operator turns promotions on.** Production stores a flag row for
   `environment_promotions` with `default: false` and one allowed account, and a
   stored row wins over the tier. After the release and the journey, an
   operator adds the rule `environments` already has: on for Hobby, Pro and
   Scale.

## Consequences

- The beta tier promises support for production-shaped use, so an
  incompatible change to these routes or commands needs a deprecation.
- `sdk/openapi.yaml` and the generated SDKs carry the routes, because they
  include every beta capability.
- A direct promotion switches services one after another. The customer page
  says so; release sets remain the atomic path.
- On Hobby, copying an environment that has its own managed database is refused,
  because the copy would be a second database on a one-database plan. The page
  names the two ways out.
- The CLI cannot resume an interrupted promotion: its preview is blocked while
  one is unfinished. The page and the message point to rollback. An API client
  that kept its promotion token can resume.
