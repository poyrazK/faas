# ADR-20261129075023: Behavior checks for sold MCP servers

- Status: Accepted (dark: API monetization routes)
- Date: 2026-11-29
- Related: ADR-20261127191645 (tool contract gate), ADR-20261128135329
  (tool safety scan), ADR-20261126175800 (MCP listing),
  ADR-20261122220000 (verification contracts)

## Context

The tool contract gate (ADR-20261127191645) refuses a production deploy of
a sold MCP server whose tool *definitions* break what paying customers were
promised. Nothing checks what the tools *return*. A deploy can keep every
name and schema and still answer every call wrongly, and customers find out
first.

Sellers can already write example calls with expected results
(`gregale-mcp.tests.json`), but `mcp server deploy --fixtures` runs them only
on that command; a `git push` or `gregale deploy` skips them. Verification
contracts (ADR-20261122220000) run MCP cases before promotion on every path,
but they are app configuration that any push may rewrite, so the commit that
breaks a tool can weaken its check in the same change. Neither is part of
what the listing promises.

## Decision

Owner decisions (2026-11-29): the checks are stored with the listing; the
gate runs only read-only calls; results are compared as a JSON subset; a
failing candidate is blocked unless an audited override admits it.

1. **Checks file.** A listing may carry behavior checks: the
   `gregale-mcp.tests.json` format (`mcphosting.SmokeSuite` version 1), at
   most `api.MCPBehaviorChecksMax` (20) cases and
   `api.MCPBehaviorChecksMaxBytes` (64 KiB). Cases are `tool`, `resource`
   or `prompt`, with the existing fixture rules. `auth` cases are refused:
   the gate reaches the candidate through a session whose challenge the
   gateway lets past its own auth, so a missing credential is never refused
   there. A case may set `match`: `subset` (the default for behavior
   checks) or `exact`.
   - **Subset:** every member of `expected_result` must be in the result
     with the same value, recursively. Arrays must have the same length and
     match element by element. Numbers compare by value. A tool result with
     `isError: true` fails unless the expected result says so too, and an
     expected `isError: false` matches a result that leaves it out (MCP's
     default). Fields
     with variable values, such as timestamps or IDs, are left out of the
     expected result.
   - **Exact:** the result must equal `expected_result`, as
     `gregale mcp smoke` compares today. An omitted `match` in a local
     fixtures file keeps meaning exact, and a tool error still fails every
     local fixture; only behavior checks default to subset and may expect
     a tool error.
2. **Read-only only.** A `tool` case must name a tool whose annotations in
   the listing's contract declare `readOnlyHint: true`. The hint is the
   seller's own statement that the call changes nothing. Publishing the
   case in the listing's checks is the seller marking it safe to run
   against every production candidate. The gate checks the hint again on
   the candidate's catalog. If the candidate dropped it, or dropped the
   tool, the case fails without calling the tool. A `prompt` case must
   name a prompt in the contract. Behavior checks need a contract, so a
   listing without one cannot carry them.
3. **Publish.** `PUT /v1/apps/{slug}/mcp-listing` takes `behavior_checks`
   (the suite JSON). apid validates it and stores it in canonical form,
   with explicit `match` and SHA-256, on the listing.
   - A republish that sends none (or `null`) keeps the stored checks, as it
     keeps the contract. Only `drop_behavior_checks` removes them.
   - A change is audited (`mcp_listing.behavior_checks_changed` with the
     old and new SHA-256), so weakening a check is a visible act.
   - `gregale mcp server listing publish --checks FILE` first runs the
     checks against the live server with the publisher's credentials
     (read-only tools only) and refuses to publish checks the live server
     already fails. A wrong expectation is caught at publish, not on the
     next deploy. The gate calls with the probe secret's token instead, so
     the CLI warns that a tool whose answer depends on the caller must give
     the same result for it.
   - `--drop-checks` removes the stored checks.
4. **Deploy gate.** In the tool contract gate, after imaged lists a
   production candidate's catalog, it runs the baseline listing's behavior
   checks.
   - **How they run.** The checks run one at a time through the same
     candidate-pinned session, with the probe secret as the bearer token
     (or none), within
     `api.MCPBehaviorChecksBudget` (60 s).
   - **What is stored.** Each result is stored on the candidate's check:
     name, kind, target, status, and a stable code (`result_mismatch` with
     the JSON path of the first difference, `tool_error`, `tool_not_found`,
     `tool_not_read_only`, `operation_failed`, `timeout`, `not_run`). The
     stored result also carries the checks' SHA-256 and the failed count. Results never quote response values.
   - **On failure.** Any failed case fails the deployment with
     `mcp_behavior_failed` like a breaking change, unless a `behavior`
     override admits it. Overrides gain a third kind (`contract`,
     `tool_scan`, `behavior`), and a check claims every kind it needs or
     none. `mcp server contract allow --behavior` and `mcp server deploy
     --accept-behavior-change --reason TEXT` record them. The deployments
     trigger never accepts a check refused for its behavior.
   - **No result.** A candidate whose catalog cannot be listed is
     unverified, as before. Its checks do not run, and a contract override
     admits it.
   - **Every deploy path.** The gate runs in imaged for every production
     candidate, so `git push`, `gregale deploy` and `mcp server deploy`
     are all checked.
5. **Visibility.** The owner sees the stored checks on the listing
   (`GET /v1/apps/{slug}/mcp-listing`, `listing get`), each candidate's
   results on its check (`GET /v1/apps/{slug}/mcp-contract`,
   `contract show`), and the failed cases in the deployment's failure
   detail and hosting receipt (`smoke.mcp_contract.behavior`). The public
   listing does not show them in this version.

## Consequences

- A seller cannot ship a regression in a read-only tool's answers without an
  audited reason, whatever the deploy path.
- Tools with side effects stay unchecked in production. Their sellers keep
  using fixtures on previews and environment branches.
- Each production deploy of a listed app with checks takes up to 60 s
  longer and makes up to 20 extra calls to the candidate, which the seller's
  code serves (not metered to any consumer).
- Release order: data (migration) → imaged + apid → CLI. Until imaged is
  released, deploys run no checks. An older apid ignores
  `behavior_checks`; the CLI notices the response carries no checks and
  says the publish did not store them.
