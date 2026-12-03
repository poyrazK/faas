# ADR-20261203075738 · Usage costs by project and by member

- **Status:** accepted
- **Date:** 2026-12-03
- **Scope:** `pkg/billing` (grouping), `pkg/apid/costbreakdown` (names and members), `pkg/apid/apidserver` (`by` on the costs routes, organization usage page), `pkg/authz` (`org.view_member_usage`), `cmd/gregale` (`billing costs --by`), `docs/billing.md`
- **Uses:** ADR-566 (attributed usage evidence), ADR-20261031211500 (organization costs and budgets), ADR-202610171903 (organization application quota ownership)

## Context

An organization that owns its resources pays for its apps. Its owners can read
the month's attributed costs (`GET /v1/orgs/{slug}/billing/costs`,
`gregale billing costs --org SLUG`): one line per app and meter. They cannot
answer "which project costs the most?" or "whose apps are these?" without
adding the lines up by hand. Every allocation already carries the app,
project, environment and deployment that produced it (ADR-566), so the
answer needs no new evidence, only grouping.

## Decision

1. **`by` on the costs report.** `GET /v1/billing/costs` and
   `GET /v1/orgs/{slug}/billing/costs` take `by=project|creator|deployer`. The
   response then carries `breakdown: {by, groups[]}`. A group has an `id`, a
   `name`, a `kind`, its `net_millicents` and the same total per meter
   (`meter`, `unit`, `quantity`, `net_millicents`), largest cost first. The
   groups add up to the meters' allocated totals exactly: they are sums of the
   report's own allocations, so the allowance shares (ADR-566) stay as they
   are. Without `by` the report is unchanged.
2. **What each grouping means.**
   - `project`: the allocation's `project_id`, named by the project's slug.
     Apps outside a project form one group, kind `none`.
   - `creator`: the member who created the app (`apps.account_id`), named by
     their email. It does not change during the month.
   - `deployer`: the member who made the deployment that ran
     (`deployments.deployed_by_user_id`), named by their email. A deployment
     with no member (a GitHub push, an old anonymous deploy) is grouped by
     how it was made (`deployed_via`: `github`, `api`, …), kind `automation`.
     App usage that names no deployment that still exists (caches, previews,
     sandboxes, a deleted app) is one group "No deployment", kind `none`.
     One app's month can split across people as they deploy it.
   - Lines with no app (a job billed on its own) form one group, kind `job`,
     under `creator` and `deployer`; under `project` they follow their
     `project_id`.
   - Usage of the account itself, with neither an app nor a job (object
     storage), is one group under every grouping, kind `account`.
   - A member who left keeps their group, named by their email; erased
     accounts share one group of kind `deleted` with no `id`.
3. **Who sees members.** `by=creator` and `by=deployer` need the new
   organization action `org.view_member_usage`: owner, admin and billing.
   Developers and viewers keep the per-app report and `by=project`, which
   every member can read today (refused: `403 forbidden` naming the action).
   On a personal account every grouping is allowed; there is one member.
4. **CLI.** `gregale billing costs [--org SLUG] --by project|creator|deployer`
   prints one row per group (name, net cost, share of the known usage) after
   the usual header; `--json` prints the report with `breakdown`.
5. **Dashboard.** `/dashboard/orgs/{slug}/usage` shows the month's cost by
   project for every member, and by creator and by deployer for owners,
   admins and billing members. The organization page links to it. Only an
   organization that owns its resources has usage of its own; for any other
   the page says its apps are billed to the members who created them.

## Consequences

- No migration and no new evidence: the breakdown is as complete as the
  report. Coverage gaps and missing bill components show as they do today.
- Names are read when the report is built (apps, projects, deployments and
  accounts by ID). A month with many deployments makes `by=deployer` the
  slowest grouping; it reads each deployment once.
- Member emails are shown only to the roles that already manage members or
  money.
- Plan fees, seats and invoice-only charges stay outside the breakdown, as
  they are outside the per-app report.
