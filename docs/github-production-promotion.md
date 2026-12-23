# Promote and roll back staged production releases

Move a staged release to production from the pull request that produced it,
let checked releases promote on their own, or roll back to the release that
served before. After each traffic switch Gregale checks the production URL
and records which deployment answered.

## Promote from a reviewed pull request

Promote the staged release built from a merged pull request by passing the
pull request's URL.

```sh
gregale release traffic promote --from-pr https://github.com/OWNER/REPO/pull/42 --app shop-api
```

The CLI shows the original staged candidate, its serving predecessor, and
the check status before asking for confirmation. It saves the plan before
requesting traffic. If an agent connection needs approval, open the review
link, then use `gregale release traffic promote --resume PLAN_ID` from the
same CLI profile and state directory. The resumed request uses the original
guards and attempt ID. For a staged public HTTP release with a configured
production GET path without a query or fragment, Gregale queues the check
when the promotion commits. The check continues if the CLI disconnects.
The CLI reports pending until the production URL returns a response
attributed to the exact release.

Hosted MCP accepts `pull_request_url` with `app` and `reason` in
`gregale_plan_promotion`. Apply with `gregale_promote_deployment` and the
same plan ID after approval. If a newer candidate is staged, the serving
release changes, or the configuration is edited, the original plan is stale
and traffic stays in place.

Use `gregale release timeline DEPLOYMENT_ID` or `gregale_get_deployment`
with the same deployment ID to read the check and current traffic. The
check retries inconclusive routing responses for up to three minutes.
It records a verified response, an attributed failure, an unavailable
result at the end of the retry window, or a superseded result if traffic
moved before verification. An attributed failure can link to the captured
request and a guarded rollback review.

To wait for the production GET, use `gregale release wait DEPLOYMENT_ID --for ProductionVerified`
or call `gregale_wait_deployment` with the same app and deployment ID and
`until: production_verified`. The wait reads the recorded check while Gregale
verifies the release in the background. Success requires an attributed 2xx
and the exact release at 100% traffic in the current snapshot. The result
reports failure, supersession, and unavailable evidence separately.

If the wait times out with a pending check, reuse its deployment ID and
promotion attempt. Pass the attempt as `--attempt` in the CLI or
`promotion_attempt_id` in MCP. A timeout leaves the background check running.

## Promote staged releases automatically

An app admin can opt in after configuring zero-traffic staging for the app's
bound GitHub production branch. Once enabled, newly staged releases can take
production traffic when the exact release passes its required checks and
approvals. Gregale checks the production branch head, the serving predecessor,
and release freezes before the guarded traffic switch.

```sh
gregale release automation enable --app shop-api
gregale release automation status --app shop-api
```

To start checked releases at 1% and advance through the balanced canary,
enable automatic promotion with `--rollout balanced`.

```sh
gregale release automation enable --app shop-api --rollout balanced
```

The same deployment moves through 1%, 10%, 50%, and 100% using Gregale's
canary health checks. The release stays at 0% if the canary worker is
unavailable. If the canary aborts, Gregale restores the serving predecessor
and pauses automatic promotion. Use the release timeline to see the current
step, traffic split, and hold or abort reason. The production response check
runs after traffic reaches 100%.

The server verifies the canonical production URL after the switch and
records which deployment answered. Use the release page,
`gregale release timeline DEPLOYMENT_ID`, or MCP
`gregale_get_deployment` to follow that release. An inconclusive observation
is retried for up to ten minutes. The recorded promotion attempt remains
available for a manual verification after that window.

A production rollback pauses automatic promotion. After it settles, use
`gregale release automation resume --app shop-api` to allow freshly staged
releases to promote with the same rollout strategy. Use `disable` to turn off automatic promotion for future releases. Use the existing canary abort action to stop a rollout already receiving traffic.

## Roll back to the recorded predecessor

Roll a failed promotion back to the release that served before it.

```sh
gregale release rollback --app shop-api --from-promotion ATTEMPT_ID
```

Use the promotion attempt ID from the production check. Gregale shows the
recorded predecessor, the release it would replace, and the rollback
preflight before asking for confirmation. After agent approval or an
interruption, run the same command with the same reason to resume. Gregale
follows the checked operation. When the promotion has an attributed failure
on a GET path, Gregale queues the same GET as the rollback commits and checks
that the exact restored release answers on the canonical production URL.
Verification continues after the CLI or MCP disconnects. If a different
release takes traffic before the rollback, the operation is blocked.

```sh
gregale release rollback status shop-api --operation ROLLBACK_ID --wait
```

The operation reports cutover and verification separately. The check retries
inconclusive responses for up to three minutes. If a newer release takes
traffic before an exact response is verified, the check reports `superseded`.

In hosted MCP, pass `promotion_attempt_id`, `app`, and `reason` to
`gregale_plan_rollback`, then call `gregale_apply_rollback` with its `plan_id`.
Repeat with the same plan after approval. For a queued GET, use the returned
`rollback_status` reference to `gregale_get_rollback` with the operation ID.
A new session can read the retained verification by that ID.

## Related

- [Stage production releases from GitHub](github-staged-production.md)
- [Diagnose a failed production check](github-production-checks.md)
- [Progressive rollouts](rollouts.md)
- [PR preview environments](preview-environments.md)
