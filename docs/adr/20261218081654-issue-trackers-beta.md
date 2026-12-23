# ADR-20261218081654: GitHub and Linear trackers join beta; Slack splits out and stays preview

- **Status:** proposed (owner decisions 2026-12-18: GitHub and Linear move to
  beta now, Slack becomes its own preview capability; the owner registers the
  Linear OAuth application and the deploy provisions it; Hobby, Pro and Scale;
  a production journey on Gregale-owned test accounts gates the flip)
- **Date:** 2026-12-18
- **Amends:** ADR-20261207194149 (Issues beta: `issue-trackers` stayed
  preview until a production run of the OAuth applications)
- **Related:** ADR-1463 (tracker links), ADR-1467 (native GitHub tickets),
  ADR-1470 (durable Linear connections), ADR-1476 (provider callbacks),
  ADR-1478 (Linear OAuth), ADR-1480 (inbound tracker lifecycle), ADR-1483
  (sync health), ADR-1484 (sync notifications), ADR-20261101160300 (GitHub
  connector app bindings)

## Context

ADR-20261207194149 moved six Issues capabilities to beta and kept
`issue-trackers` in preview: its integrations depend on the platform's Slack and
Linear OAuth applications, which had never run on production.

`issue-trackers` covers two different kinds of integration:

- **Ticket trackers.** GitHub and Linear links, native ticket creation, opt-in
  lifecycle sync, provider callbacks (`/hooks/issue-trackers`), sync health,
  the review queue and sync notifications. Sync notifications are delivered
  through the Issues inbox and app webhooks (ADR-1484); they do not need Slack.
- **Slack.** The workspace installation (`/oauth/slack`), interactivity and
  events (`/integrations/slack`), Slack routing, and native Slack alerts and
  responses. Slack destinations and test sends are dashboard actions on the
  Issues pages.

What production has on 2026-12-18:

- Native GitHub tickets use the app's existing GitHub App installation and its
  bound repository (ADR-1467, ADR-20261101160300). They need no new platform
  credential.
- Linear connects either with a personal API key (ADR-1470) or through the
  platform Linear OAuth application (ADR-1478). The OAuth application is not
  configured: `FAAS_LINEAR_OAUTH_CLIENT_ID`, `FAAS_LINEAR_OAUTH_CLIENT_SECRET` and
  `FAAS_LINEAR_OAUTH_REDIRECT_URI` are operator-provisioned lines in apid's
  `/etc/faas/sealed.env`, and none is set. With all three unset, Connect is
  hidden; a partial set refuses apid boot.
- The `FAAS_ISSUE_SLACK_*` application is not configured either.
- The stored `issue_trackers` platform flag is `default: false` with one
  allowed account (ADR-20261207194149).

## Decision

1. **Split Slack out.** A new catalog capability `issue-slack` (preview,
   parent `issues`, Hobby/Pro/Scale, own platform flag `issue_slack`) takes the
   Slack routes from `issue-trackers`: `/oauth/slack`, `/integrations/slack` and
   `/dashboard/apps/{}/issues/slack-routing`. The Slack dashboard actions on the
   Issues pages (save or clear a Slack destination, test send, team Slack
   destinations) and native Slack delivery are refused or skipped while
   `issue-slack` is off for the account. Before the catalog change ships,
   production stores `issue_slack` with the same value as `issue_trackers`, so
   no account gains or loses Slack. Slack moves to beta in a later ADR, after
   the Gregale Slack application runs on production.
2. **`issue-trackers` becomes GitHub and Linear.** Its description becomes
   "Link issues to GitHub and Linear tickets and keep them in sync." It keeps
   its routes minus the Slack ones, and moves to **beta** on Hobby, Pro and
   Scale after step 5 passes: catalog maturity `beta`, the flag's stored value
   set to `default: true`, the preview notes removed from the GitHub and Linear
   sections of `docs/issues.md` and `docs/issues-reference.md` (Slack sections
   keep theirs and now name `issue-slack`), and inventory row 180 splits into
   a beta GitHub/Linear row and a preview Slack row.
3. **The Linear OAuth application is Gregale's.** The owner registers it in
   Gregale's Linear workspace with `read,write` user-actor consent and the
   exact callback `https://<public apid host>/oauth/linear/callback`. Its three
   values go into apid's `/etc/faas/sealed.env` on every control-plane node.
   The control-plane converge fails when that file sets some but not all of
   the three, before apid is restarted, the way it already fails on a missing
   `DATABASE_URL`. The client secret never leaves the sealed file.
4. **Docs.** The operator notes gain a "Linear OAuth on production" section:
   register, fill the three sealed values, reconverge, check Connect appears.
   The customer guide names both Linear paths (OAuth Connect, API key).
5. **Production evidence gates the flip.** A journey `TestIssueTrackers`
   (tier full) runs on production with Gregale-owned test accounts:
   - GitHub: an app bound to the fixture repository the Gregale GitHub App
     can see; link an existing GitHub issue, create a native ticket, close it
     on GitHub and see the Gregale issue stay open without a fixing
     deployment (ADR-1480), reopen it.
   - Linear: connect with the test workspace's API key, create a native Linear
     ticket, deliver a signed Linear callback (accepted once, a replay answers
     duplicate, a forged signature is refused), disconnect.
   - The journey skips each provider when its secrets are absent.
     Secrets: the existing `GREGALE_E2E_GITHUB_REPO` fixture repository (with
     the `gh` CLI), plus `GREGALE_E2E_LINEAR_API_KEY`,
     `GREGALE_E2E_LINEAR_TEAM_ID` and `GREGALE_E2E_LINEAR_WEBHOOK_SECRET`. The
     journey's API key is a bearer credential, so no session MFA step is needed.
   OAuth consent needs a person in a browser, so the owner connects Linear
   through OAuth once on production and the result (connection metadata, a
   native ticket created through it) is recorded as evidence beside the
   journey run.

## Consequences

- Paid accounts get GitHub and Linear ticket integrations with no
  allowlisting once the flag's default is true. The tracker limits in
  `pkg/api/limits.go` apply unchanged.
- Slack stays preview and invisible to accounts outside it; customers who
  want Slack alerts use app webhooks, as in the Issues beta.
- A partial Linear OAuth configuration is caught by converge rather than by an
  apid boot loop.
- The flip needs: the release carrying steps 1–4, the owner-registered Linear
  application, the test repository and workspace credentials, a passing
  journey and the one OAuth evidence run.

## Rollout

1. Store `issue_slack` on production with `issue_trackers`' value (operator,
   before the release that carries the split).
2. Ship the split, the converge check and the journey (one PR, flag values
   unchanged).
3. Owner registers the Linear OAuth application; operator fills the sealed
   values and reconverges.
4. Run `TestIssueTrackers` on production and the OAuth evidence run.
5. Flip PR: catalog `beta`, docs, inventory; then set `issue_trackers` to
   `default: true` (owner OK) and mark this ADR accepted.
