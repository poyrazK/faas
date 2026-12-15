# ADR-20261206183000 · Issues ingest accepts workload identity; rollbacks regress resolved issues

- **Status:** accepted.
- **Date:** 2026-12-06
- **Amends:** ADR-380 (Gregale Issues) ingest authentication and regression rule.
- **Builds on:** ADR-1140 (workload identity tokens, `queueleases.WorkloadScopeFor`).
- **Findings:** prod hunt r131, r132, r136, r142 (2026-12-05).

## Context

Exception reporters authenticate with a `g_issue_` token bound to one deployment.
On production this failed in four ways:

1. **r131.** The token is bound to the deployment it was created for, but the
   customer stores it as an app secret that every later deployment inherits.
   After the next deploy, events were filed under the old release, or refused
   once that release was gone. Customers had to rotate a secret on every deploy.
2. **r132.** After a rollback, the older release serves again. Its events did not
   regress an issue resolved in the newer, rolled-back release, because the
   regression rule only counts releases newer than the fix.
3. **r136.** Tokens expire after at most 90 days, and nothing warned before the
   reporters went silent.
4. **r142.** Renaming the app broke every token, because ingest resolved the path
   slug and compared it with the token's app.

## Decision

1. **Workload identity.** Issues ingest accepts a workload-identity JWT with
   audience `gregale:issues` (`workloadidentity.IssuesAudience`).
   - apid verifies it with the shared workload verifier through
     `queueleases.WorkloadScopeFor`: signature, audience, an app the path names,
     and a live instance.
   - apid files the event under the deployment that instance runs, and under that
     deployment's scope as environment: production → `application`, otherwise
     the stage scope.
   - There is no stored credential, so there is nothing to rotate or expire.
   - vmmd already mints these tokens on the loopback identity endpoint, so no
     guest or vmmd change is needed.
2. **SDK fallback.** The Node, Python and Go reporters use a `g_issue_` token
   when one is passed or set in `GREGALE_ISSUE_TOKEN`.
   - Otherwise they fetch and cache a `gregale:issues` token from
     `FAAS_WORKLOAD_IDENTITY_ENDPOINT`.
   - After a 401 they retry each event once with a fresh token.
   - Outside a VM with no token, construction fails with the same
     "ingest token required" error as before.
3. **Manual tokens stay** for reporters off the platform.
   - Ingest resolves the token's app by ID.
   - It accepts any path slug that names that app: the current slug, or a
     previous one no other app holds (`queueleases.PathNamesApp`).
4. **Rollback regression.** An event for a resolved issue regresses it when:
   - it comes from a release created after the fix, as before; or
   - it comes from an older release that is `live` while the fix deployment is
     not (`IssueRolledBack`).

   An older release still draining while the fix is live does not regress.

## Consequences

- Reporters on Gregale need no configuration beyond the app slug and API URL.
- r136 remains only for manual tokens. Expiry warnings for those are a separate
  change.
- The manual-token path keeps its per-deployment binding, including its stage
  environment check. `IssueDeploymentScope` also accepts the deployment's own
  scope as its environment, so workload reports from stage deployments of
  standalone apps resolve.
- Workload tokens carry no token ID, so the store's revocation check does not
  apply to them. Stopping the instance revokes them.
