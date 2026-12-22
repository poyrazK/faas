# ADR-20261222120000 · Agents read one issue in full

Proposed 2026-12-22. First slice of "investigate this issue". Extends
ADR-20261216063414 (hosted incident tools) and ADR-1633 (management MCP error
triage).

## Context

An agent could not investigate a Gregale issue. The management MCP server had
no Issues tools. The hosted inbox could list four open issues, but not open
one. The stack trace, crash logs and first release were only in the API, the
CLI and the dashboard.

## Decision

Add read-only tools on both surfaces:

- Management MCP, `diagnose` toolset: `gregale_list_issues` and
  `gregale_get_issue`.
- Hosted agent inbox: `gregale_get_issue`, next to its existing
  `gregale_list_issues`.

Both build the answer with `issues.BuildEvidence`. It holds the newest
retained occurrence (frames, causes, breadcrumbs, crash logs), the first
release that recorded the issue, recent releases, routes and impact counts.
`previous_release` (management MCP) or `previous_release_id` (hosted) names the
release that served before the first one in the same environment, so the agent
can compare the pair.

- **Access is unchanged.** Management MCP needs the app's diagnostic consent.
  Exception text and crash logs are application output, so a scoped connection
  reads issues only from environments whose logs it may read: production and
  its named environments. The list sets `environments_withheld` when it left
  some out.
  The hosted tool needs a read-authorized API key and refuses app workload
  tokens. Plans without Issues do not see the MCP tools.
- **No identities.** Customer, tenant, team and assignee IDs are left out.
  Every application string passes the ingest redactor again and is marked
  untrusted.
- **Omissions are named.** `omitted` lists each kind of evidence that was
  missing or cut. The first release is reported only when the whole release
  history was read. An unknown one is never guessed.
- **Frames.** The innermost frame comes first, then the app's own frames are
  kept ahead of library frames when some must be cut. An order that was not
  stored is recovered from the raw stack, or reported as `unknown`.
- **Impact.** Unattributed events are reported next to identified customers, so
  zero customers is not read as no impact.
- **The 4 KiB inbox.** The hosted tool prepares three sizes and sends the
  largest that fits.

`first_release` is where the issue was first recorded. It is not proof that
the release caused it, and the tool description says so.

## Consequences

No migration, flag or API schema change. The deployment summary's `previous`
now stays in the summarized release's environment. The hosted tool follows the existing
`FAAS_AGENT_OBSERVABILITY` switch. A hosted agent run that explains the cause,
and a drafted fix, are separate decisions.
