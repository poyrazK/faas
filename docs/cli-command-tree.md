# The CLI command tree

Gregale's CLI names every command the same way: a singular noun, an optional
subnoun, then a standard verb.

```
gregale <noun> [<subnoun>] <verb> [<target>] [flags]

gregale cron create --app my-api --schedule "0 * * * *" --path /tick
gregale release get 42
gregale env set --app my-api DATABASE_URL=postgres://...
gregale app scale my-api --ram 512
```

The earlier names keep working. Scripts, CI workflows and agents that call
`gregale crons add` or `gregale deploys status` run exactly as before.

## What changed

- **Nouns are singular.** `cron`, `release`, `app`, `domain` and `webhook`
  replace `crons`, `deploys`, `apps`, `domains` and `webhooks`.
- **Verbs are standard.**
  - `list`, `get`, `create`, `update` and `delete` act on records.
  - `set` and `unset` change settings.
  - `info`, `show`, `add` and `rm` still run as the standard verb.
- **Related commands share a noun.** For example:
  - `release` holds deployments, rollouts, canaries, traffic splits, approvals and freezes.
  - `env` holds an app's variables and secrets.
  - `alert` holds rules, channels, incidents, SLOs and checks.
  - `api` holds routes, the OpenAPI spec, consumers and tenants.
- **`app` takes the verb first.** `gregale app scale my-api` replaces
  `gregale app my-api scale`. The app can also come from `--app` or from the
  linked checkout.
- **One flag per concept.** `--env`, `--release`, `--cursor`, `--since`,
  `--until` and `--follow` work on every command that takes that concept.
  The earlier spellings (`--scope`, `--deployment`, `--after`, `--from`, …)
  keep working.
- **A few daily verbs stay at the top level:** `init`, `dev`, `deploy`,
  `logs`, `status`, `open`, `rollback`, `run`, `add`, `link`,
  `login`, `start` and `menu`.

Run `gregale help --all` to see every noun by family, and `gregale <noun>` to
see its verbs.

## What you see

- Help, shell completion and the [CLI reference](cli-reference.md) use the new names.
- Run an earlier name in a terminal and the CLI prints one line on stderr
  naming the new one:

  ```
  Tip: 'gregale crons list my-api' is now 'gregale cron list my-api'; the earlier name keeps working.
  ```

- `--json` and `--non-interactive` runs never print the tip, so scripts that
  parse output are unaffected.
- `gregale help --all --operator` lists every earlier name with the command
  that now holds it.

## For scripts and agents

Earlier names stay accepted for at least twelve months, and removing any of
them takes its own announcement. Move scripts to the new names when you next
touch them. The tables below map each earlier name.

<!-- BEGIN GENERATED: earlier names (TestCliTreeMigrationGuideFresh) -->

## Earlier commands

| Earlier | Now |
|---|---|
| `gregale agent-contexts` | `gregale agent context` |
| `gregale agents` | `gregale agent` |
| `gregale alerts` | `gregale alert` |
| `gregale analytics` | `gregale metric requests` |
| `gregale app-volumes` | `gregale app volume` |
| `gregale approvals` | `gregale release approval` |
| `gregale apps` | `gregale app list` |
| `gregale audit-events` | `gregale audit` |
| `gregale bindings` | `gregale app binding` |
| `gregale cache` | `gregale edge cache` |
| `gregale canary` | `gregale release canary` |
| `gregale capabilities` | `gregale feature list` |
| `gregale channels` | `gregale alert channel` |
| `gregale chaos` | `gregale test` |
| `gregale claim` | `gregale account claim create` |
| `gregale connect` | `gregale github` |
| `gregale consumers` | `gregale api consumer` |
| `gregale context` | `gregale config context get` |
| `gregale cors` | `gregale edge cors` |
| `gregale crons` | `gregale cron` |
| `gregale customer-operations` | `gregale operation` |
| `gregale dashboards` | `gregale dashboard` |
| `gregale delayed-task` | `gregale cron create --at` |
| `gregale deliver` | `gregale webhook deliver` |
| `gregale deploy-tokens` | `gregale app deploy-token` |
| `gregale deployment` | `gregale release` |
| `gregale deployments` | `gregale release list` |
| `gregale deploys` | `gregale release` |
| `gregale diff` | `gregale environment diff` |
| `gregale doctor` | `gregale deploy check` |
| `gregale domains` | `gregale domain` |
| `gregale edge-rule-lists` | `gregale edge rule-list` |
| `gregale edge-rules` | `gregale edge rule` |
| `gregale events` | `gregale event` |
| `gregale flags` | `gregale flag` |
| `gregale freeze` | `gregale release freeze` |
| `gregale functions` | `gregale function` |
| `gregale incidents` | `gregale alert incident` |
| `gregale insights` | `gregale insight` |
| `gregale inspect` | `gregale app health --explain` |
| `gregale invitations` | `gregale org` |
| `gregale invocations` | `gregale invocation` |
| `gregale invoices` | `gregale billing invoices` |
| `gregale invoke` | `gregale invocation run` |
| `gregale issues` | `gregale debug issue` |
| `gregale jobs` | `gregale job` |
| `gregale keys` | `gregale key` |
| `gregale log-drains` | `gregale logs drain` |
| `gregale metrics` | `gregale metric` |
| `gregale mfa` | `gregale account mfa` |
| `gregale mirror` | `gregale release mirror` |
| `gregale openapi` | `gregale api spec` |
| `gregale operations` | `gregale job` |
| `gregale orgs` | `gregale org` |
| `gregale overage-cap` | `gregale billing spend-cap` |
| `gregale park` | `gregale app park` |
| `gregale plan` | `gregale billing plan` |
| `gregale platform-tenants` | `gregale api tenant` |
| `gregale previews` | `gregale feature` |
| `gregale profile` | `gregale config profile` |
| `gregale projects` | `gregale project` |
| `gregale ps` | `gregale app instances` |
| `gregale release-automation` | `gregale release automation` |
| `gregale release-checks` | `gregale release checks` |
| `gregale release-follow` | `gregale release follow` |
| `gregale release-gates` | `gregale release gate` |
| `gregale release-open` | `gregale release open` |
| `gregale release-rebuild` | `gregale release rebuild` |
| `gregale release-stop` | `gregale release stop` |
| `gregale route-resources` | `gregale metric resources` |
| `gregale routes` | `gregale api route` |
| `gregale runs` | `gregale sandbox` |
| `gregale sandbox-browser` | `gregale sandbox browser` |
| `gregale sandbox-checkpoints` | `gregale sandbox checkpoint` |
| `gregale sandbox-connector` | `gregale sandbox connector` |
| `gregale sandbox-desktop` | `gregale sandbox desktop` |
| `gregale sandbox-dev` | `gregale sandbox dev` |
| `gregale sandbox-egress-addresses` | `gregale sandbox egress address` |
| `gregale sandbox-egress-policy` | `gregale sandbox egress policy` |
| `gregale sandbox-handoff` | `gregale sandbox handoff` |
| `gregale sandbox-jobs` | `gregale sandbox job` |
| `gregale sandbox-network-policy` | `gregale sandbox network policy` |
| `gregale sandbox-preview-domains` | `gregale sandbox preview domain` |
| `gregale sandbox-preview-policy` | `gregale sandbox preview policy` |
| `gregale sandbox-sdk` | `gregale sandbox sdk` |
| `gregale sandbox-sessions` | `gregale sandbox session` |
| `gregale sandbox-telemetry` | `gregale sandbox telemetry` |
| `gregale sandbox-templates` | `gregale sandbox template` |
| `gregale sandbox-tools` | `gregale sandbox tool` |
| `gregale sandbox-volumes` | `gregale sandbox volume` |
| `gregale scan` | `gregale deploy --plan` |
| `gregale scheduled-releases` | `gregale release schedule` |
| `gregale secrets` | `gregale env` |
| `gregale send` | `gregale event send` |
| `gregale slo` | `gregale alert slo list --window` |
| `gregale slos` | `gregale alert slo` |
| `gregale stored-workflows` | `gregale workflow stored` |
| `gregale synthetics` | `gregale alert check` |
| `gregale tail` | `gregale invocation watch` |
| `gregale throttle-suggestions` | `gregale edge rule suggest --rate-limits` |
| `gregale trace` | `gregale debug trace` |
| `gregale traffic` | `gregale release traffic` |
| `gregale triggers` | `gregale trigger` |
| `gregale trusted-publishers` | `gregale registry key` |
| `gregale upload-cache` | `gregale config upload-cache` |
| `gregale usage` | `gregale billing usage` |
| `gregale verify` | `gregale release check` |
| `gregale wake` | `gregale app wake` |
| `gregale wake-ahead` | `gregale app wake-ahead` |
| `gregale wake-timeline` | `gregale app wake-timeline` |
| `gregale web-agents` | `gregale agent` |
| `gregale webhooks` | `gregale webhook` |
| `gregale workers` | `gregale worker` |
| `gregale workflows` | `gregale workflow` |

## Earlier paths

| Earlier | Now |
|---|---|
| `gregale account billing-connection status` | `gregale account billing-connection get` |
| `gregale account billing-run schedule-delete` | `gregale account billing-run schedule delete` |
| `gregale account billing-run schedule-set` | `gregale account billing-run schedule set` |
| `gregale account billing-run schedule` | `gregale account billing-run schedule get` |
| `gregale account dpa` | `gregale account dpa get` |
| `gregale account health` | `gregale account health get` |
| `gregale account slo` | `gregale alert slo list --account` |
| `gregale agent-contexts bindings` | `gregale agent context binding list` |
| `gregale agent-contexts build` | `gregale agent context refresh` |
| `gregale agent-contexts builds` | `gregale agent context build list` |
| `gregale agent-contexts needs answer` | `gregale agent context needs respond` |
| `gregale agent-contexts package git checks off` | `gregale agent package checks disable` |
| `gregale agent-contexts package git checks` | `gregale agent package checks` |
| `gregale agent-contexts package proposals discard` | `gregale agent package proposals reject` |
| `gregale agent-contexts package proposals open-pr` | `gregale agent package proposals submit` |
| `gregale agent-contexts package propose` | `gregale agent package proposals create` |
| `gregale agent-contexts package` | `gregale agent package` |
| `gregale agent-contexts runs outcome` | `gregale agent context outcome set` |
| `gregale agent-contexts versions` | `gregale agent context version list` |
| `gregale agents adopt` | `gregale agent adopt` |
| `gregale agents allowances create` | `gregale agent allowance create` |
| `gregale agents allowances list` | `gregale agent allowance list` |
| `gregale agents allowances revoke` | `gregale agent allowance revoke` |
| `gregale agents allowances update` | `gregale agent allowance update` |
| `gregale agents approvals approve` | `gregale agent approval approve` |
| `gregale agents approvals deny` | `gregale agent approval deny` |
| `gregale agents approvals list` | `gregale agent approval list` |
| `gregale agents capture` | `gregale agent capture` |
| `gregale agents connections get` | `gregale agent connection get` |
| `gregale agents connections list` | `gregale agent connection list` |
| `gregale agents connections revoke` | `gregale agent connection revoke` |
| `gregale agents connections start` | `gregale agent connection start` |
| `gregale agents conversations budget` | `gregale agent conversation budget` |
| `gregale agents conversations delete` | `gregale agent conversation delete` |
| `gregale agents conversations file-get` | `gregale agent conversation file get` |
| `gregale agents conversations get` | `gregale agent conversation get` |
| `gregale agents conversations list` | `gregale agent conversation list` |
| `gregale agents conversations messages` | `gregale agent conversation message list` |
| `gregale agents conversations send` | `gregale agent conversation send` |
| `gregale agents conversations start` | `gregale agent conversation start` |
| `gregale agents conversations stop` | `gregale agent conversation stop` |
| `gregale agents conversations token-create` | `gregale agent conversation token create` |
| `gregale agents conversations token-revoke` | `gregale agent conversation token revoke` |
| `gregale agents conversations watch` | `gregale agent conversation watch` |
| `gregale agents dev` | `gregale agent dev` |
| `gregale agents directory get` | `gregale agent directory get` |
| `gregale agents directory list` | `gregale agent directory list` |
| `gregale agents export` | `gregale agent export` |
| `gregale agents failures-explain` | `gregale agent failure explain` |
| `gregale agents failures-explanations` | `gregale agent failure explanation list` |
| `gregale agents failures-fix-apply` | `gregale agent failure fix apply` |
| `gregale agents failures-fix` | `gregale agent failure fix create` |
| `gregale agents failures-fixes` | `gregale agent failure fix list` |
| `gregale agents failures` | `gregale agent failure list` |
| `gregale agents inputs list` | `gregale agent input list` |
| `gregale agents inputs respond` | `gregale agent input respond` |
| `gregale agents listings accept` | `gregale agent listing accept` |
| `gregale agents listings create` | `gregale agent listing create` |
| `gregale agents listings list` | `gregale agent listing list` |
| `gregale agents listings pending` | `gregale agent listing pending` |
| `gregale agents listings reject` | `gregale agent listing reject` |
| `gregale agents listings revoke` | `gregale agent listing revoke` |
| `gregale agents mcp-generate` | `gregale agent mcp generate` |
| `gregale agents memories accept` | `gregale agent memory accept` |
| `gregale agents memories clear` | `gregale agent memory clear` |
| `gregale agents memories delete` | `gregale agent memory delete` |
| `gregale agents memories list` | `gregale agent memory list` |
| `gregale agents memories update` | `gregale agent memory update` |
| `gregale agents missions budget` | `gregale agent mission budget` |
| `gregale agents missions cancel` | `gregale agent mission cancel` |
| `gregale agents missions events` | `gregale agent mission events` |
| `gregale agents missions feed` | `gregale agent mission feed` |
| `gregale agents missions finish` | `gregale agent mission finish` |
| `gregale agents missions get` | `gregale agent mission get` |
| `gregale agents missions invite` | `gregale agent mission invite` |
| `gregale agents missions join` | `gregale agent mission join` |
| `gregale agents missions list` | `gregale agent mission list` |
| `gregale agents missions participants` | `gregale agent mission participants` |
| `gregale agents missions read` | `gregale agent mission read` |
| `gregale agents missions revoke` | `gregale agent mission revoke` |
| `gregale agents missions start` | `gregale agent mission start` |
| `gregale agents missions task accept` | `gregale agent mission task accept` |
| `gregale agents missions task answer` | `gregale agent mission task answer` |
| `gregale agents missions task attach` | `gregale agent mission task attach` |
| `gregale agents missions task block` | `gregale agent mission task block` |
| `gregale agents missions task cancel` | `gregale agent mission task cancel` |
| `gregale agents missions task claim` | `gregale agent mission task claim` |
| `gregale agents missions task comment` | `gregale agent mission task comment` |
| `gregale agents missions task complete` | `gregale agent mission task complete` |
| `gregale agents missions task create` | `gregale agent mission task create` |
| `gregale agents missions task detach` | `gregale agent mission task detach` |
| `gregale agents missions task download` | `gregale agent mission task download` |
| `gregale agents missions task fail` | `gregale agent mission task fail` |
| `gregale agents missions task get` | `gregale agent mission task get` |
| `gregale agents missions task list` | `gregale agent mission task list` |
| `gregale agents missions task redact` | `gregale agent mission task redact` |
| `gregale agents missions task release` | `gregale agent mission task release` |
| `gregale agents missions task renew` | `gregale agent mission task renew` |
| `gregale agents missions task reopen` | `gregale agent mission task reopen` |
| `gregale agents missions task run` | `gregale agent mission task run` |
| `gregale agents missions watch` | `gregale agent mission watch` |
| `gregale agents missions worker create` | `gregale agent mission worker create` |
| `gregale agents oauth-clients create` | `gregale agent oauth client create` |
| `gregale agents oauth-clients delete` | `gregale agent oauth client delete` |
| `gregale agents oauth-clients list` | `gregale agent oauth client list` |
| `gregale agents offers charge-waive` | `gregale agent offer charge waive` |
| `gregale agents offers charges` | `gregale agent offer charge list` |
| `gregale agents offers delete` | `gregale agent offer delete` |
| `gregale agents offers dispute-accept` | `gregale agent offer dispute accept` |
| `gregale agents offers dispute-reject` | `gregale agent offer dispute reject` |
| `gregale agents offers disputes` | `gregale agent offer dispute list` |
| `gregale agents offers get` | `gregale agent offer get` |
| `gregale agents offers key-delete` | `gregale agent offer key delete` |
| `gregale agents offers keys` | `gregale agent offer key list` |
| `gregale agents offers limits-set` | `gregale agent offer limits set` |
| `gregale agents offers limits` | `gregale agent offer limits get` |
| `gregale agents offers link-create` | `gregale agent offer link create` |
| `gregale agents offers link-revoke` | `gregale agent offer link revoke` |
| `gregale agents offers list` | `gregale agent offer list` |
| `gregale agents offers page-set` | `gregale agent offer page set` |
| `gregale agents offers page` | `gregale agent offer page get` |
| `gregale agents offers plan-delete` | `gregale agent offer plan delete` |
| `gregale agents offers plan-set` | `gregale agent offer plan set` |
| `gregale agents offers plans` | `gregale agent offer plan list` |
| `gregale agents offers ratings` | `gregale agent offer rating list` |
| `gregale agents offers schedule-delete` | `gregale agent offer schedule delete` |
| `gregale agents offers schedules` | `gregale agent offer schedule list` |
| `gregale agents offers set` | `gregale agent offer set` |
| `gregale agents offers signup-approve` | `gregale agent offer signup approve` |
| `gregale agents offers signup-hold` | `gregale agent offer signup hold` |
| `gregale agents offers signups` | `gregale agent offer signup list` |
| `gregale agents offers widget-delete` | `gregale agent offer widget delete` |
| `gregale agents offers widget-set` | `gregale agent offer widget set` |
| `gregale agents offers widget` | `gregale agent offer widget get` |
| `gregale agents pull` | `gregale agent pull` |
| `gregale agents purchases get` | `gregale agent purchase get` |
| `gregale agents purchases list` | `gregale agent purchase list` |
| `gregale agents purchases policies` | `gregale agent purchase policy list` |
| `gregale agents purchases policy-clear` | `gregale agent purchase policy clear` |
| `gregale agents purchases policy-set` | `gregale agent purchase policy set` |
| `gregale agents purchases wallet-create` | `gregale agent purchase wallet create` |
| `gregale agents purchases wallet-delete` | `gregale agent purchase wallet delete` |
| `gregale agents purchases wallet-pause` | `gregale agent purchase wallet pause` |
| `gregale agents purchases wallet-resume` | `gregale agent purchase wallet resume` |
| `gregale agents purchases wallets` | `gregale agent purchase wallet list` |
| `gregale agents remotes create` | `gregale agent remote create` |
| `gregale agents remotes list` | `gregale agent remote list` |
| `gregale agents remotes revoke` | `gregale agent remote revoke` |
| `gregale agents remotes update` | `gregale agent remote update` |
| `gregale agents replay` | `gregale agent replay` |
| `gregale agents rollout get` | `gregale agent rollout get` |
| `gregale agents rollout promote` | `gregale agent rollout promote` |
| `gregale agents rollout rollback` | `gregale agent rollout rollback` |
| `gregale agents rules-check` | `gregale agent rule check` |
| `gregale agents runs approvals` | `gregale agent run approval list` |
| `gregale agents runs approve` | `gregale agent run approve` |
| `gregale agents runs choose` | `gregale agent run choose` |
| `gregale agents runs compare` | `gregale agent run compare` |
| `gregale agents runs deny` | `gregale agent run deny` |
| `gregale agents runs get` | `gregale agent run get` |
| `gregale agents runs list` | `gregale agent run list` |
| `gregale agents runs rewind` | `gregale agent run rewind` |
| `gregale agents runs start` | `gregale agent run start` |
| `gregale agents runs steps` | `gregale agent run steps` |
| `gregale agents runs trace` | `gregale agent run trace` |
| `gregale agents score delete` | `gregale agent score delete` |
| `gregale agents score list` | `gregale agent score list` |
| `gregale agents score set` | `gregale agent score set` |
| `gregale agents scoring get` | `gregale agent scoring get` |
| `gregale agents stats` | `gregale agent stats` |
| `gregale agents team list` | `gregale agent team list` |
| `gregale agents team run` | `gregale agent team run` |
| `gregale agents telemetry create` | `gregale agent telemetry create` |
| `gregale agents telemetry delete` | `gregale agent telemetry delete` |
| `gregale agents telemetry list` | `gregale agent telemetry list` |
| `gregale agents telemetry update` | `gregale agent telemetry update` |
| `gregale agents test` | `gregale agent test` |
| `gregale agents tests` | `gregale agent tests` |
| `gregale agents trace delete` | `gregale agent trace delete` |
| `gregale agents trace get` | `gregale agent trace get` |
| `gregale agents trace list` | `gregale agent trace list` |
| `gregale agents trace settings` | `gregale agent trace settings` |
| `gregale agents trace stats` | `gregale agent trace stats` |
| `gregale agents validate` | `gregale agent validate` |
| `gregale ai app-limit` | `gregale ai app-limit get` |
| `gregale ai app-limit` | `gregale ai app-limit set` |
| `gregale ai content-policy` | `gregale ai content-policy get` |
| `gregale ai content-policy` | `gregale ai content-policy set` |
| `gregale ai credit` | `gregale ai credit buy` |
| `gregale ai credit` | `gregale ai credit get` |
| `gregale ai customer-limits` | `gregale ai customer-limit get` |
| `gregale ai customer-limits` | `gregale ai customer-limit set` |
| `gregale ai integrations` | `gregale ai integration` |
| `gregale ai models` | `gregale ai model list` |
| `gregale ai quality-alerts` | `gregale ai quality-alert list` |
| `gregale ai request-policy` | `gregale ai request-policy get` |
| `gregale ai request-policy` | `gregale ai request-policy set` |
| `gregale ai tag-limits` | `gregale ai tag-limit get` |
| `gregale ai tag-limits` | `gregale ai tag-limit set` |
| `gregale alerts rotate-secret` | `gregale alert secret rotate` |
| `gregale approvals approve` | `gregale release approve` |
| `gregale approvals off` | `gregale release approval disable` |
| `gregale approvals reject` | `gregale release reject` |
| `gregale apps move` | `gregale app move` |
| `gregale apps purge` | `gregale app purge` |
| `gregale apps restore` | `gregale app restore` |
| `gregale apps rm` | `gregale app delete` |
| `gregale apps streaming-cap` | `gregale app streaming-cap` |
| `gregale billing budget-preview` | `gregale billing budgets create --dry-run` |
| `gregale billing egress-overage` | `gregale billing egress-overage get` |
| `gregale billing egress-overage` | `gregale billing egress-overage set` |
| `gregale billing payment-method` | `gregale billing payment-method get` |
| `gregale billing portal` | `gregale billing portal open` |
| `gregale bindings object-storage keyless` | `gregale app binding object-storage convert` |
| `gregale bindings probe-policy` | `gregale app binding probe-policy set` |
| `gregale bindings smoke` | `gregale app binding call` |
| `gregale bindings verification-runs` | `gregale app binding verification` |
| `gregale bucket backup restore-drill` | `gregale bucket backup drill run` |
| `gregale bucket backup restore-to-bucket-apply` | `gregale bucket backup recovery apply` |
| `gregale bucket backup restore-to-bucket-plan` | `gregale bucket backup recovery plan` |
| `gregale bucket backup retention-apply` | `gregale bucket backup retention apply` |
| `gregale bucket backup retention-plan` | `gregale bucket backup retention plan` |
| `gregale bucket backup retention-preview` | `gregale bucket backup retention review` |
| `gregale bucket backup retention-unlock` | `gregale bucket backup guard clear` |
| `gregale bucket copy-sources` | `gregale bucket copy-source` |
| `gregale bucket deletions start` | `gregale bucket deletion create` |
| `gregale bucket deletions status` | `gregale bucket deletion get` |
| `gregale bucket deletions` | `gregale bucket deletion` |
| `gregale bucket encryption-keys` | `gregale bucket encryption keys` |
| `gregale bucket encryption` | `gregale bucket encryption set` |
| `gregale bucket object-lock clear-default` | `gregale bucket object-lock clear` |
| `gregale bucket object-lock` | `gregale bucket object-lock set` |
| `gregale bucket protection event-hold` | `gregale bucket protection event-hold set` |
| `gregale bucket protection legal-hold` | `gregale bucket protection legal-hold get` |
| `gregale bucket protection legal-hold` | `gregale bucket protection legal-hold set` |
| `gregale bucket reconcile status` | `gregale bucket inventory get` |
| `gregale bucket reconcile` | `gregale bucket inventory` |
| `gregale bucket sync apply-review` | `gregale bucket sync recovery apply` |
| `gregale bucket sync preflight` | `gregale bucket sync check` |
| `gregale bucket sync recovery-cleanup` | `gregale bucket sync recovery prune` |
| `gregale bucket sync recovery-status` | `gregale bucket sync recovery status` |
| `gregale bucket sync review-candidates` | `gregale bucket sync recovery review` |
| `gregale bucket sync rollback-review` | `gregale bucket sync recovery rollback` |
| `gregale bucket uploads abort` | `gregale bucket multipart cancel` |
| `gregale bucket uploads status` | `gregale bucket multipart get` |
| `gregale bucket uploads` | `gregale bucket multipart` |
| `gregale bucket version-delete` | `gregale bucket version delete` |
| `gregale bucket versions` | `gregale bucket version` |
| `gregale cache GET` | `gregale edge cache set --method GET` |
| `gregale cache HEAD` | `gregale edge cache set --method HEAD` |
| `gregale canary gate` | `gregale release canary evidence` |
| `gregale chaos inject` | `gregale test chaos` |
| `gregale connect github` | `gregale github connect` |
| `gregale consumers billing-policy-delete` | `gregale api consumer billing-policy delete` |
| `gregale consumers billing-policy-set` | `gregale api consumer billing-policy set` |
| `gregale consumers billing-policy` | `gregale api consumer billing-policy get` |
| `gregale consumers credit-grant` | `gregale api consumer credit grant` |
| `gregale consumers credit-void` | `gregale api consumer credit void` |
| `gregale consumers identities` | `gregale api consumer identity list` |
| `gregale consumers identity-delete` | `gregale api consumer identity delete` |
| `gregale consumers key-create` | `gregale api consumer key create` |
| `gregale consumers key-revoke` | `gregale api consumer key revoke` |
| `gregale consumers overdue-holds` | `gregale api consumer overdue-hold list` |
| `gregale consumers plan-create` | `gregale api consumer plan create` |
| `gregale consumers plan-history` | `gregale api consumer plan history` |
| `gregale consumers plan-update` | `gregale api consumer plan update` |
| `gregale consumers plans` | `gregale api consumer plan list` |
| `gregale consumers quote` | `gregale api consumer quote get` |
| `gregale consumers rate-card-create` | `gregale api consumer rate-card create` |
| `gregale consumers rate-cards` | `gregale api consumer rate-card list` |
| `gregale consumers set-plan` | `gregale api consumer plan set` |
| `gregale consumers signup-delete` | `gregale api consumer signup delete` |
| `gregale consumers signup-set` | `gregale api consumer signup set` |
| `gregale consumers signup` | `gregale api consumer signup get` |
| `gregale consumers spend-cap-delete` | `gregale api consumer spend-cap delete` |
| `gregale consumers spend-cap-set` | `gregale api consumer spend-cap set` |
| `gregale consumers statement-draft` | `gregale api consumer statement draft` |
| `gregale consumers statement-export` | `gregale api consumer statement export` |
| `gregale consumers statement-finalize` | `gregale api consumer statement finalize` |
| `gregale consumers statement-handoff` | `gregale api consumer statement handoff` |
| `gregale consumers statement-show` | `gregale api consumer statement get` |
| `gregale consumers trial-end` | `gregale api consumer trial end` |
| `gregale consumers trial-set` | `gregale api consumer trial set` |
| `gregale consumers trial` | `gregale api consumer trial get` |
| `gregale consumers usage-alerts` | `gregale api consumer alerts` |
| `gregale context presets` | `gregale config preset` |
| `gregale context save` | `gregale config preset create` |
| `gregale context set` | `gregale config context set` |
| `gregale context use` | `gregale config preset apply` |
| `gregale crons fire-now` | `gregale cron run get` |
| `gregale crons next` | `gregale cron get --next` |
| `gregale customer-operations attention-summary` | `gregale operation attention summary` |
| `gregale customer-operations attention` | `gregale operation attention list` |
| `gregale customer-operations bindings` | `gregale operation binding generate` |
| `gregale customer-operations delivery-attempts` | `gregale operation delivery attempts` |
| `gregale customer-operations delivery` | `gregale operation delivery get` |
| `gregale customer-operations outcome-summary` | `gregale operation outcome summary` |
| `gregale customer-operations retry-delivery` | `gregale operation delivery retry` |
| `gregale data-api advanced fixture build` | `gregale data-api advanced fixture export` |
| `gregale data-api advanced migration guide` | `gregale data-api advanced migration explain` |
| `gregale data-api advanced migration preview` | `gregale data-api advanced migration check` |
| `gregale data-api advanced rotation preflight` | `gregale data-api advanced rotation check` |
| `gregale data-api advanced verify release` | `gregale data-api advanced release verify` |
| `gregale data-api advanced write-check` | `gregale data-api advanced write check` |
| `gregale data-api advanced write-readiness` | `gregale data-api advanced write readiness` |
| `gregale data-api agents mode` | `gregale data-api agents mode set` |
| `gregale data-api dev` | `gregale data-api serve` |
| `gregale data-api hooks sql` | `gregale data-api hooks export` |
| `gregale data-api storage sql` | `gregale data-api storage export` |
| `gregale debug capture-diff` | `gregale debug capture diff` |
| `gregale debug continue` | `gregale debug incident advance` |
| `gregale debug incidents note` | `gregale debug incident note create` |
| `gregale debug rollout` | `gregale debug explain` |
| `gregale delayed-task add` | `gregale cron create --at` |
| `gregale delayed-task cancel` | `gregale cron cancel` |
| `gregale delayed-task get` | `gregale cron get --one-off` |
| `gregale delayed-task info` | `gregale cron get --one-off` |
| `gregale delayed-task list` | `gregale cron list --one-off` |
| `gregale deploy abort` | `gregale release attempt cancel` |
| `gregale deploy contract` | `gregale release contract run` |
| `gregale deploy recover` | `gregale release recover` |
| `gregale deploy resolve-contract` | `gregale release contract resolve` |
| `gregale deploy resume` | `gregale release resume` |
| `gregale deploy retry` | `gregale release attempt retry` |
| `gregale deploy status` | `gregale release attempt get` |
| `gregale deployment diagnose` | `gregale release diagnose` |
| `gregale deployment diff` | `gregale release diff` |
| `gregale deployment event-check` | `gregale release event check` |
| `gregale deployment event-recovery preview` | `gregale release event-recovery list` |
| `gregale deployment event-recovery` | `gregale release event-recovery` |
| `gregale deployment migrations` | `gregale release migrations` |
| `gregale deployment notes-delivery` | `gregale release notes-delivery` |
| `gregale deployment notes` | `gregale release notes` |
| `gregale deployment repair` | `gregale release repair` |
| `gregale deployment report` | `gregale release report` |
| `gregale deployment resolve` | `gregale release resolve` |
| `gregale deployment runtime` | `gregale release runtime` |
| `gregale deployment status` | `gregale release status` |
| `gregale deployment submit-fix` | `gregale release fix submit` |
| `gregale deployment summary` | `gregale release summary` |
| `gregale deployment timeline` | `gregale release timeline` |
| `gregale deployment verify-fix` | `gregale release fix verify` |
| `gregale deployment verify` | `gregale release verify` |
| `gregale deployment visual-check` | `gregale release visual-check` |
| `gregale deployment visual` | `gregale release visual` |
| `gregale deployment wait` | `gregale release wait` |
| `gregale deployments alias` | `gregale release alias` |
| `gregale deploys cancel` | `gregale release cancel` |
| `gregale deploys clear-obsolete` | `gregale release prune` |
| `gregale deploys clear` | `gregale release hide` |
| `gregale deploys logs` | `gregale release logs` |
| `gregale deploys reorder` | `gregale release reorder` |
| `gregale deploys retry` | `gregale release retry` |
| `gregale deploys show` | `gregale release stages` |
| `gregale deploys status` | `gregale release get` |
| `gregale domains set-default` | `gregale domain default set` |
| `gregale edge-rules attack-mode` | `gregale edge rule attack-mode get` |
| `gregale edge-rules attack-mode` | `gregale edge rule attack-mode set` |
| `gregale edge-rules recipe` | `gregale edge rule recipe apply` |
| `gregale edge-rules waf-emergency-exclude` | `gregale edge rule emergency disable` |
| `gregale edge-rules waf-emergency-include` | `gregale edge rule emergency enable` |
| `gregale edge-rules waf-emergency` | `gregale edge rule emergency list` |
| `gregale edge-rules waf-exclude` | `gregale edge rule waf update` |
| `gregale edge-rules waf-review` | `gregale edge rule waf review` |
| `gregale events backfill-cancel` | `gregale event backfill cancel` |
| `gregale events backfill-items` | `gregale event backfill items` |
| `gregale events backfill-retry` | `gregale event backfill retry` |
| `gregale events backfill-status` | `gregale event backfill get` |
| `gregale events backfill` | `gregale event backfill create` |
| `gregale events deadline-alert-investigate` | `gregale event deadline-alert investigate` |
| `gregale events delivery-dead-letter` | `gregale event delivery fail` |
| `gregale events delivery-health-alerts` | `gregale event delivery alerts` |
| `gregale events delivery-retry` | `gregale event delivery retry` |
| `gregale events fanout-history` | `gregale event fanout history` |
| `gregale events notification-retry-apply` | `gregale event notification-retry apply` |
| `gregale events notification-retry-backlog` | `gregale event notification-retry list` |
| `gregale events notification-retry-plan` | `gregale event notification-retry apply --dry-run` |
| `gregale events notification-retry-reconcile` | `gregale event notification-retry reconcile` |
| `gregale events preview` | `gregale event publish --dry-run` |
| `gregale events publish-app-status` | `gregale event publication get` |
| `gregale events publish-app-verify` | `gregale event publication verify` |
| `gregale events publish-app` | `gregale event publish --app <APP>` |
| `gregale events publish-batch` | `gregale event publish --file <FILE>` |
| `gregale events recovery-cancel` | `gregale event recovery cancel` |
| `gregale events recovery-create` | `gregale event recovery create` |
| `gregale events recovery-health` | `gregale event recovery health` |
| `gregale events recovery-history` | `gregale event recovery history` |
| `gregale events recovery-items` | `gregale event recovery items` |
| `gregale events recovery-list` | `gregale event recovery list` |
| `gregale events recovery-notification-retry-history` | `gregale event recovery-notification history` |
| `gregale events recovery-notification-retry-preview` | `gregale event recovery-notification retry --dry-run` |
| `gregale events recovery-notification-retry` | `gregale event recovery-notification retry` |
| `gregale events recovery-notifications` | `gregale event recovery-notification list` |
| `gregale events recovery-pause` | `gregale event recovery pause` |
| `gregale events recovery-preflight` | `gregale event recovery check` |
| `gregale events recovery-preview` | `gregale event recovery create --dry-run` |
| `gregale events recovery-rate` | `gregale event recovery update` |
| `gregale events recovery-resume` | `gregale event recovery resume` |
| `gregale events recovery-status` | `gregale event recovery get` |
| `gregale events replay-preview` | `gregale event backfill create --dry-run` |
| `gregale events replay-retryable` | `gregale event delivery retry --retryable` |
| `gregale events schema-rollout-preview` | `gregale event schema check` |
| `gregale events subscription-capacity-command` | `gregale event subscription-capacity get` |
| `gregale events subscription-capacity-commands` | `gregale event subscription-capacity list` |
| `gregale events subscription-capacity-preview` | `gregale event subscription-capacity set --dry-run` |
| `gregale events subscription-capacity` | `gregale event subscription-capacity set` |
| `gregale events subscription-circuit-disable` | `gregale event subscription-circuit disable` |
| `gregale events subscription-circuit-reset` | `gregale event subscription-circuit reset` |
| `gregale events subscription-circuit-set` | `gregale event subscription-circuit set` |
| `gregale events subscription-circuit-status` | `gregale event subscription-circuit get` |
| `gregale events subscription-delivery-health` | `gregale event subscription health --view delivery` |
| `gregale events subscription-execution-health` | `gregale event subscription health --view execution` |
| `gregale events subscription-execution-reconciliation` | `gregale event subscription reconciliation get` |
| `gregale events subscription-health` | `gregale event subscription health` |
| `gregale events subscription-lineage-case-backfill-cancel` | `gregale event lineage scan cancel` |
| `gregale events subscription-lineage-case-backfill-pause` | `gregale event lineage scan pause` |
| `gregale events subscription-lineage-case-backfill-request` | `gregale event lineage scan create` |
| `gregale events subscription-lineage-case-backfill-resume` | `gregale event lineage scan resume` |
| `gregale events subscription-lineage-case-backfill` | `gregale event lineage scan get` |
| `gregale events subscription-lineage-cases` | `gregale event lineage case list` |
| `gregale events subscription-lineage-retry-control-plan-apply` | `gregale event lineage control apply` |
| `gregale events subscription-lineage-retry-control-plan-export` | `gregale event lineage control export` |
| `gregale events subscription-lineage-retry-control-plan-preflight` | `gregale event lineage control check` |
| `gregale events subscription-lineage-retry-control-plan-reconcile` | `gregale event lineage control reconcile` |
| `gregale events subscription-lineage-retry-export` | `gregale event lineage case export` |
| `gregale events subscription-lineage-retry-job-cancel` | `gregale event lineage job cancel` |
| `gregale events subscription-lineage-retry-job-controls-export` | `gregale event lineage receipt export` |
| `gregale events subscription-lineage-retry-job-controls-inspect` | `gregale event lineage receipt get` |
| `gregale events subscription-lineage-retry-job-controls` | `gregale event lineage receipt list` |
| `gregale events subscription-lineage-retry-job-create` | `gregale event lineage job create` |
| `gregale events subscription-lineage-retry-job-export` | `gregale event lineage job export` |
| `gregale events subscription-lineage-retry-job-pause` | `gregale event lineage job pause` |
| `gregale events subscription-lineage-retry-job-resume` | `gregale event lineage job resume` |
| `gregale events subscription-lineage-retry-job-watch` | `gregale event lineage job watch` |
| `gregale events subscription-lineage-retry-job` | `gregale event lineage job get` |
| `gregale events subscription-lineage-retry-jobs` | `gregale event lineage job list` |
| `gregale events subscription-lineage-retry-preflight` | `gregale event lineage case check` |
| `gregale events subscription-lineage-retry-preview` | `gregale event lineage case retry --dry-run` |
| `gregale events subscription-lineage-retry` | `gregale event lineage case retry` |
| `gregale events subscription-pause` | `gregale event subscription pause` |
| `gregale events subscription-reconcile-execution` | `gregale event subscription reconciliation create` |
| `gregale events subscription-resume` | `gregale event subscription resume` |
| `gregale events subscription-retry-reset` | `gregale event subscription-retry reset` |
| `gregale events subscription-retry-set` | `gregale event subscription-retry set` |
| `gregale events subscription-retry-status` | `gregale event subscription-retry get` |
| `gregale events subscription-status` | `gregale event subscription get` |
| `gregale events subscription-versions-reset` | `gregale event subscription-version reset` |
| `gregale events subscription-versions-set` | `gregale event subscription-version set` |
| `gregale events subscription-versions-status` | `gregale event subscription-version get` |
| `gregale events subscriptions` | `gregale event subscription list` |
| `gregale events workflow-backfill` | `gregale event backfill create --workflow-name <WORKFLOW-NAME>` |
| `gregale events workflow-replay-preview` | `gregale event backfill create --workflow-name <WORKFLOW-NAME> --dry-run` |
| `gregale flags edge-list` | `gregale flag edge list` |
| `gregale flags edge-rm` | `gregale flag edge delete` |
| `gregale flags edge-set` | `gregale flag edge set` |
| `gregale flags experiments create` | `gregale flag experiment create` |
| `gregale flags experiments delete` | `gregale flag experiment delete` |
| `gregale flags experiments get` | `gregale flag experiment get` |
| `gregale flags experiments holdout get` | `gregale flag experiment holdout get` |
| `gregale flags experiments holdout report` | `gregale flag experiment holdout report` |
| `gregale flags experiments holdout set` | `gregale flag experiment holdout set` |
| `gregale flags experiments layers create` | `gregale flag experiment layer create` |
| `gregale flags experiments layers delete` | `gregale flag experiment layer delete` |
| `gregale flags experiments layers list` | `gregale flag experiment layer list` |
| `gregale flags experiments list` | `gregale flag experiment list` |
| `gregale flags experiments results` | `gregale flag experiment result get` |
| `gregale flags experiments ship` | `gregale flag experiment promote` |
| `gregale flags experiments start` | `gregale flag experiment start` |
| `gregale flags experiments stop` | `gregale flag experiment stop` |
| `gregale flags init` | `gregale flag init` |
| `gregale flags kill` | `gregale flag kill set` |
| `gregale flags notifications clear` | `gregale flag notify clear` |
| `gregale flags notifications get` | `gregale flag notify get` |
| `gregale flags notifications set` | `gregale flag notify set` |
| `gregale flags off` | `gregale flag disable` |
| `gregale flags on` | `gregale flag enable` |
| `gregale flags percent` | `gregale flag rollout set` |
| `gregale flags rule-add` | `gregale flag rule create` |
| `gregale flags rule-rm` | `gregale flag rule delete` |
| `gregale flags stale` | `gregale flag stale list` |
| `gregale flags unkill` | `gregale flag kill unset` |
| `gregale github bind` | `gregale github link` |
| `gregale incidents note` | `gregale alert incident update --note <NOTE>` |
| `gregale insights cohorts create` | `gregale insight cohort create` |
| `gregale insights cohorts delete` | `gregale insight cohort delete` |
| `gregale insights cohorts get` | `gregale insight cohort get` |
| `gregale insights cohorts list` | `gregale insight cohort list` |
| `gregale insights cohorts refresh` | `gregale insight cohort refresh` |
| `gregale insights cohorts update` | `gregale insight cohort update` |
| `gregale insights destinations create` | `gregale insight destination create` |
| `gregale insights destinations delete` | `gregale insight destination delete` |
| `gregale insights destinations list` | `gregale insight destination list` |
| `gregale insights events` | `gregale insight event list` |
| `gregale insights funnel` | `gregale insight funnel get` |
| `gregale insights keys create` | `gregale insight key create` |
| `gregale insights keys delete` | `gregale insight key delete` |
| `gregale insights keys list` | `gregale insight key list` |
| `gregale insights requests` | `gregale insight request list` |
| `gregale insights retention` | `gregale insight retention get` |
| `gregale insights saved compare` | `gregale insight saved compare` |
| `gregale insights saved delete` | `gregale insight saved delete` |
| `gregale insights saved get` | `gregale insight saved get` |
| `gregale insights saved list` | `gregale insight saved list` |
| `gregale insights saved run` | `gregale insight saved run` |
| `gregale insights saved save` | `gregale insight saved create` |
| `gregale insights settings get` | `gregale insight setting get` |
| `gregale insights settings set` | `gregale insight setting set` |
| `gregale invitations accept` | `gregale org invitation accept` |
| `gregale invitations peek` | `gregale org invitation peek` |
| `gregale issues bulk` | `gregale debug issue update --issues <ISSUES>` |
| `gregale issues compare-releases` | `gregale debug issue releases compare` |
| `gregale issues compound-alerts get` | `gregale debug issue compound-alert get` |
| `gregale issues compound-alerts preview` | `gregale debug issue compound-alert set --dry-run` |
| `gregale issues compound-alerts remove` | `gregale debug issue compound-alert delete` |
| `gregale issues compound-alerts save` | `gregale debug issue compound-alert set` |
| `gregale issues compound-alerts` | `gregale debug issue compound-alert` |
| `gregale issues create-token` | `gregale debug issue token create` |
| `gregale issues explanations` | `gregale debug issue explanation list` |
| `gregale issues fix-open-pr` | `gregale debug issue fix open-pr` |
| `gregale issues fix-show` | `gregale debug issue fix get` |
| `gregale issues fix` | `gregale debug issue fix start` |
| `gregale issues fixes` | `gregale debug issue fix list` |
| `gregale issues frequency-alerts` | `gregale debug issue frequency get` |
| `gregale issues frequency-alerts` | `gregale debug issue frequency set` |
| `gregale issues impact-alert` | `gregale debug issue impact-alert get` |
| `gregale issues impact-alert` | `gregale debug issue impact-alert set` |
| `gregale issues lifecycle-alerts get` | `gregale debug issue lifecycle-alert get` |
| `gregale issues lifecycle-alerts preview` | `gregale debug issue lifecycle-alert set --dry-run` |
| `gregale issues lifecycle-alerts save` | `gregale debug issue lifecycle-alert set` |
| `gregale issues lifecycle-alerts` | `gregale debug issue lifecycle-alert` |
| `gregale issues ownership-rules` | `gregale debug issue ownership-rule get` |
| `gregale issues ownership-rules` | `gregale debug issue ownership-rule set` |
| `gregale issues revoke-token` | `gregale debug issue token revoke` |
| `gregale issues source-maps publish` | `gregale debug issue source-map publish` |
| `gregale issues source-maps retire` | `gregale debug issue source-map retire` |
| `gregale issues source-maps status` | `gregale debug issue source-map get` |
| `gregale issues source-maps` | `gregale debug issue source-map` |
| `gregale issues tokens` | `gregale debug issue token list` |
| `gregale jobs artifact-download` | `gregale job artifact download` |
| `gregale jobs artifact-url` | `gregale job artifact get` |
| `gregale jobs next` | `gregale job get --next` |
| `gregale jobs replay-failed` | `gregale job replay` |
| `gregale keys grace-window` | `gregale key grace-window set` |
| `gregale mcp approval-channels` | `gregale mcp server approval channels` |
| `gregale mcp approval-channels` | `gregale mcp server approvals get` |
| `gregale mcp approval-channels` | `gregale mcp server approvals set` |
| `gregale mcp approval-defaults` | `gregale mcp approval get` |
| `gregale mcp approval-defaults` | `gregale mcp approval set` |
| `gregale mcp call` | `gregale mcp client call` |
| `gregale mcp complete` | `gregale mcp client complete` |
| `gregale mcp config` | `gregale mcp server export` |
| `gregale mcp connections approvals` | `gregale mcp connection approval get` |
| `gregale mcp connections approvals` | `gregale mcp connection approval set` |
| `gregale mcp connections limits` | `gregale mcp connection limit get` |
| `gregale mcp connections limits` | `gregale mcp connection limit set` |
| `gregale mcp connections plan-mandate` | `gregale mcp connection mandate get` |
| `gregale mcp connections plan-mandate` | `gregale mcp connection mandate set` |
| `gregale mcp connections` | `gregale mcp connection` |
| `gregale mcp invocation-run` | `gregale mcp server invocation run` |
| `gregale mcp monitor provider-check` | `gregale mcp server monitor check` |
| `gregale mcp prompt-get` | `gregale mcp client render` |
| `gregale mcp prompts` | `gregale mcp client prompts` |
| `gregale mcp readiness attention release` | `gregale mcp readiness attention reopen` |
| `gregale mcp readiness maintenance cancel` | `gregale alert maintenance cancel` |
| `gregale mcp readiness maintenance create` | `gregale alert maintenance create` |
| `gregale mcp readiness maintenance list` | `gregale alert maintenance list` |
| `gregale mcp readiness notifications` | `gregale mcp readiness notification` |
| `gregale mcp readiness pagerduty acknowledgements` | `gregale alert pagerduty ack-sync` |
| `gregale mcp readiness pagerduty disable` | `gregale alert pagerduty disable` |
| `gregale mcp readiness pagerduty get` | `gregale alert pagerduty get` |
| `gregale mcp readiness pagerduty set` | `gregale alert pagerduty set` |
| `gregale mcp readiness reminder-defaults` | `gregale mcp readiness reminder` |
| `gregale mcp resource-read` | `gregale mcp client read` |
| `gregale mcp resource-watch` | `gregale mcp client watch` |
| `gregale mcp resources` | `gregale mcp client resources` |
| `gregale mcp retirements acknowledge-manual` | `gregale mcp server retirements ack` |
| `gregale mcp task-cancel` | `gregale mcp client cancel` |
| `gregale mcp task-get` | `gregale mcp client status` |
| `gregale mcp task-group-ack` | `gregale mcp client group ack` |
| `gregale mcp task-group-respond` | `gregale mcp client group respond` |
| `gregale mcp task-group-review` | `gregale mcp client group review` |
| `gregale mcp task-group-status` | `gregale mcp client group status` |
| `gregale mcp task-group-stop` | `gregale mcp client group stop` |
| `gregale mcp task-group-submit` | `gregale mcp client group submit` |
| `gregale mcp task-group-watch` | `gregale mcp client group watch` |
| `gregale mcp task-inbox` | `gregale mcp client inbox` |
| `gregale mcp task-respond` | `gregale mcp client respond` |
| `gregale mcp task-wait` | `gregale mcp client wait` |
| `gregale mcp tasks bindings` | `gregale mcp server tasks bind` |
| `gregale mcp tasks execution` | `gregale mcp server tasks run` |
| `gregale mcp tasks intent` | `gregale mcp server tasks review` |
| `gregale mcp tasks observer` | `gregale mcp observer` |
| `gregale mcp tasks rehearsal` | `gregale mcp server tasks rehearse` |
| `gregale mcp tasks release` | `gregale mcp server tasks deploy` |
| `gregale mcp tasks source-review` | `gregale mcp server tasks audit` |
| `gregale mcp team cap` | `gregale mcp server team update --cap <CAP>` |
| `gregale mcp team role` | `gregale mcp server team update --role <ROLE>` |
| `gregale mcp team transfer` | `gregale mcp server team handoff` |
| `gregale mcp tools` | `gregale mcp client tools` |
| `gregale mcp uptime` | `gregale mcp server uptime get` |
| `gregale openapi dry-run` | `gregale api spec import --dry-run` |
| `gregale openapi preview` | `gregale api spec apply --dry-run` |
| `gregale operations policy list` | `gregale job lock-policy list` |
| `gregale operations policy retire` | `gregale job lock-policy delete` |
| `gregale operations policy upsert` | `gregale job lock-policy set` |
| `gregale orgs agent-policy` | `gregale org agent policy` |
| `gregale orgs invitations list-all` | `gregale org invitation list --all` |
| `gregale orgs invitations` | `gregale org invitation` |
| `gregale orgs keys` | `gregale org key` |
| `gregale orgs members change-role` | `gregale org members update` |
| `gregale orgs owner-add` | `gregale org owner grant` |
| `gregale orgs owner-remove` | `gregale org owner revoke` |
| `gregale orgs seat-usage` | `gregale org usage` |
| `gregale orgs standards application` | `gregale org standards adoption get` |
| `gregale orgs standards local-intent` | `gregale org standards local set` |
| `gregale orgs standards operation abort` | `gregale org standards operation cancel` |
| `gregale orgs standards reviews preview` | `gregale org standards reviews approve --dry-run` |
| `gregale orgs support-access` | `gregale org support` |
| `gregale orgs transfer-ownership` | `gregale org owner set` |
| `gregale pipeline access` | `gregale pipeline access approve` |
| `gregale pipeline access` | `gregale pipeline access check` |
| `gregale pipeline access` | `gregale pipeline access review` |
| `gregale pipeline connection guide` | `gregale pipeline connection explain` |
| `gregale pipeline connection guide` | `gregale pipeline connection guide get` |
| `gregale pipeline evolve` | `gregale pipeline evolution review` |
| `gregale pipeline freshness` | `gregale pipeline freshness get` |
| `gregale pipeline freshness` | `gregale pipeline freshness set` |
| `gregale pipeline indexes` | `gregale pipeline index approve` |
| `gregale pipeline indexes` | `gregale pipeline index check` |
| `gregale pipeline indexes` | `gregale pipeline index review` |
| `gregale pipeline operations` | `gregale pipeline work update` |
| `gregale platform-tenants activation` | `gregale api tenant activation get` |
| `gregale platform-tenants activation` | `gregale api tenant activation wait` |
| `gregale platform-tenants billing-policy-delete` | `gregale api tenant billing-policy delete` |
| `gregale platform-tenants billing-policy-set` | `gregale api tenant billing-policy set` |
| `gregale platform-tenants billing-policy` | `gregale api tenant billing-policy get` |
| `gregale platform-tenants credentials-apply` | `gregale api tenant credentials apply` |
| `gregale platform-tenants credentials-list` | `gregale api tenant credentials list` |
| `gregale platform-tenants credit-grant` | `gregale api tenant credit grant` |
| `gregale platform-tenants credit-void` | `gregale api tenant credit void` |
| `gregale platform-tenants feature-create` | `gregale api tenant feature create` |
| `gregale platform-tenants feature-delete` | `gregale api tenant feature delete` |
| `gregale platform-tenants feature-grant` | `gregale api tenant feature grant` |
| `gregale platform-tenants feature-rename` | `gregale api tenant feature rename` |
| `gregale platform-tenants feature-revoke` | `gregale api tenant feature revoke` |
| `gregale platform-tenants feature-route-create` | `gregale api tenant route create` |
| `gregale platform-tenants feature-route-delete` | `gregale api tenant route delete` |
| `gregale platform-tenants feature-routes` | `gregale api tenant route list` |
| `gregale platform-tenants feature-show` | `gregale api tenant feature get` |
| `gregale platform-tenants features` | `gregale api tenant feature list` |
| `gregale platform-tenants link-consumer` | `gregale api tenant consumer link` |
| `gregale platform-tenants link-surface` | `gregale api tenant surface link` |
| `gregale platform-tenants outreach-allow` | `gregale api tenant outreach allow` |
| `gregale platform-tenants outreach-approve` | `gregale api tenant outreach approve` |
| `gregale platform-tenants outreach-connect` | `gregale api tenant outreach connect` |
| `gregale platform-tenants outreach-disconnect` | `gregale api tenant outreach disconnect` |
| `gregale platform-tenants outreach-dismiss` | `gregale api tenant outreach dismiss` |
| `gregale platform-tenants outreach-message` | `gregale api tenant outreach read` |
| `gregale platform-tenants outreach-messages` | `gregale api tenant outreach list` |
| `gregale platform-tenants outreach-set` | `gregale api tenant outreach set` |
| `gregale platform-tenants outreach-stop` | `gregale api tenant outreach stop` |
| `gregale platform-tenants outreach` | `gregale api tenant outreach get` |
| `gregale platform-tenants overdue-holds` | `gregale api tenant overdue-hold list` |
| `gregale platform-tenants plan-create` | `gregale api tenant plan create` |
| `gregale platform-tenants plan-history` | `gregale api tenant plan history` |
| `gregale platform-tenants plan-update` | `gregale api tenant plan update` |
| `gregale platform-tenants plans` | `gregale api tenant plan list` |
| `gregale platform-tenants ranking` | `gregale api tenant ranking list` |
| `gregale platform-tenants rate-card-create` | `gregale api tenant rate-card create` |
| `gregale platform-tenants rate-cards` | `gregale api tenant rate-card list` |
| `gregale platform-tenants set-plan` | `gregale api tenant plan set` |
| `gregale platform-tenants spend-cap-delete` | `gregale api tenant spend-cap delete` |
| `gregale platform-tenants spend-cap-set` | `gregale api tenant spend-cap set` |
| `gregale platform-tenants statement-draft` | `gregale api tenant statement draft` |
| `gregale platform-tenants statement-export` | `gregale api tenant statement export` |
| `gregale platform-tenants statement-finalize` | `gregale api tenant statement finalize` |
| `gregale platform-tenants statement-handoff` | `gregale api tenant statement handoff` |
| `gregale platform-tenants statement-show` | `gregale api tenant statement get` |
| `gregale platform-tenants trial-end` | `gregale api tenant trial end` |
| `gregale platform-tenants trial-set` | `gregale api tenant trial set` |
| `gregale platform-tenants trial` | `gregale api tenant trial get` |
| `gregale platform-tenants upgrade-link` | `gregale api tenant plan link` |
| `gregale postgres app-wake` | `gregale postgres app-wake set` |
| `gregale postgres backup refresh-status` | `gregale postgres backup get` |
| `gregale postgres backup-schedule-issues` | `gregale postgres backup schedule issues` |
| `gregale postgres backup-schedule-recovery` | `gregale postgres backup schedule recover` |
| `gregale postgres compute-policy-status` | `gregale postgres compute-policy status` |
| `gregale postgres compute-policy` | `gregale postgres compute-policy set` |
| `gregale postgres incident` | `gregale postgres incident get` |
| `gregale postgres migration preflight` | `gregale postgres migration check` |
| `gregale postgres overage` | `gregale postgres overage get` |
| `gregale postgres overage` | `gregale postgres overage set` |
| `gregale postgres previews` | `gregale postgres previews set` |
| `gregale postgres promotion-capture preview` | `gregale postgres promotion capture plan` |
| `gregale postgres promotion-capture` | `gregale postgres promotion capture` |
| `gregale postgres recovery-ci dispatch` | `gregale postgres recovery ci run` |
| `gregale postgres recovery-ci issue-credential` | `gregale postgres recovery ci create` |
| `gregale postgres recovery-ci preflight` | `gregale postgres recovery ci plan` |
| `gregale postgres recovery-ci` | `gregale postgres recovery ci` |
| `gregale postgres recovery-record` | `gregale postgres recovery export` |
| `gregale postgres rehearsal preview-switch` | `gregale postgres rehearsal switch plan` |
| `gregale postgres rehearsal verify-probe` | `gregale postgres rehearsal probe verify` |
| `gregale postgres resize-status` | `gregale postgres resize status` |
| `gregale postgres restore-drill-check` | `gregale postgres drill check` |
| `gregale postgres restore-drill-list` | `gregale postgres drill list` |
| `gregale postgres restore-drill-plan` | `gregale postgres drill plan` |
| `gregale postgres restore-drill-policy` | `gregale postgres drill policy` |
| `gregale postgres restore-drill-run` | `gregale postgres drill run` |
| `gregale postgres restore-drill-schedule run-now` | `gregale postgres drill schedule run` |
| `gregale postgres restore-drill-schedule` | `gregale postgres drill schedule` |
| `gregale postgres restore-drill-status` | `gregale postgres drill status` |
| `gregale postgres restore-switch` | `gregale postgres switch` |
| `gregale postgres schema manifest` | `gregale postgres schema generate` |
| `gregale postgres schema snapshot` | `gregale postgres schema capture` |
| `gregale postgres suspend-timeout` | `gregale postgres suspend-timeout set` |
| `gregale preview check-build` | `gregale preview build check` |
| `gregale preview compare-route` | `gregale preview route compare` |
| `gregale preview first` | `gregale preview first run` |
| `gregale preview require-browser-check` | `gregale preview browser require` |
| `gregale preview retry-browser-check` | `gregale preview browser retry` |
| `gregale preview submit-fix` | `gregale preview fix submit` |
| `gregale preview track-fix` | `gregale preview fix track` |
| `gregale preview verify-fix` | `gregale preview fix verify` |
| `gregale previews join` | `gregale feature join` |
| `gregale previews leave` | `gregale feature leave` |
| `gregale projects environments abort` | `gregale environment cancel` |
| `gregale projects environments backup-alerts` | `gregale environment backup alerts` |
| `gregale projects environments backup-check` | `gregale environment backup check` |
| `gregale projects environments backup-coverage` | `gregale environment backup coverage` |
| `gregale projects environments backup-policy` | `gregale environment backup policy` |
| `gregale projects environments backup-refresh` | `gregale environment backup refresh` |
| `gregale projects environments env history` | `gregale environment env history` |
| `gregale projects environments env list` | `gregale environment env list` |
| `gregale projects environments env purge-history` | `gregale environment env version purge` |
| `gregale projects environments env push` | `gregale environment env push` |
| `gregale projects environments env set` | `gregale environment env set` |
| `gregale projects environments env unset` | `gregale environment env unset` |
| `gregale projects environments gitops adoption-preview` | `gregale environment gitops adopt --dry-run` |
| `gregale projects environments gitops promotion-plan` | `gregale environment gitops promotion create --dry-run` |
| `gregale projects environments gitops promotion-pr` | `gregale environment gitops promotion create` |
| `gregale projects environments gitops remove-override` | `gregale environment gitops override delete` |
| `gregale projects environments gitops rollback-plan` | `gregale environment gitops recovery create --dry-run` |
| `gregale projects environments gitops rollback-pr` | `gregale environment gitops recovery create` |
| `gregale projects environments preflight` | `gregale environment check` |
| `gregale projects environments preview` | `gregale environment promote --dry-run` |
| `gregale projects environments recover-migration` | `gregale environment migration recover` |
| `gregale projects environments release-sets cancel-stage` | `gregale environment release-sets stage cancel` |
| `gregale projects environments release-sets prepare-deactivation` | `gregale environment release-sets deactivation prepare` |
| `gregale projects environments release-sets prepare-rollback` | `gregale environment release-sets rollback --prepare` |
| `gregale projects environments release-sets stage-status` | `gregale environment release-sets stage status` |
| `gregale projects environments release-sets stage` | `gregale environment release-sets stage create` |
| `gregale projects environments release-sets verification-runs` | `gregale environment release-sets verification` |
| `gregale projects environments writer-evidence` | `gregale environment writer evidence` |
| `gregale projects environments` | `gregale environment` |
| `gregale projects preview-secrets` | `gregale project preview secret` |
| `gregale queue dead-letter-replay` | `gregale queue dlq replay` |
| `gregale queue dead-letter` | `gregale queue dlq list` |
| `gregale queue tail` | `gregale queue watch` |
| `gregale realtime drain-status` | `gregale realtime drain status` |
| `gregale realtime send-principal` | `gregale realtime send --principal <PRINCIPAL>` |
| `gregale redis cli` | `gregale redis exec` |
| `gregale registry published` | `gregale registry deploy` |
| `gregale rollback switch` | `gregale release rollback status` |
| `gregale rollback targets` | `gregale release rollback target list` |
| `gregale routes awake` | `gregale api route activity` |
| `gregale routes health profile-history` | `gregale api route health profiles` |
| `gregale routes health review-release` | `gregale api route health check --review` |
| `gregale routes lifecycle prepare-approval` | `gregale api route lifecycle prepare` |
| `gregale routes migration gate` | `gregale api route migration check` |
| `gregale routes migration server-check` | `gregale api route migration verify` |
| `gregale routes monitor preview` | `gregale api route monitor set --dry-run` |
| `gregale routes monitor regression` | `gregale api route regression get` |
| `gregale run controls binding` | `gregale sandbox binding controls` |
| `gregale run controls customer` | `gregale sandbox customer budget` |
| `gregale run controls task` | `gregale sandbox task budget` |
| `gregale run deliveries download-url` | `gregale sandbox delivery sign` |
| `gregale run environments build` | `gregale sandbox environment publish` |
| `gregale run tasks invoke` | `gregale sandbox task call` |
| `gregale runs workflow rerun` | `gregale sandbox workflow retry` |
| `gregale sandbox-browser act` | `gregale sandbox browser action run` |
| `gregale sandbox-browser captcha-channels` | `gregale sandbox browser captcha` |
| `gregale sandbox-browser extract` | `gregale sandbox browser data extract` |
| `gregale sandbox-browser live` | `gregale sandbox browser watch` |
| `gregale sandbox-browser load-state` | `gregale sandbox browser state import` |
| `gregale sandbox-browser pdf` | `gregale sandbox browser pdf generate` |
| `gregale sandbox-browser recipes save` | `gregale sandbox browser recipes create` |
| `gregale sandbox-browser rules` | `gregale sandbox browser rule` |
| `gregale sandbox-browser save-state` | `gregale sandbox browser state export` |
| `gregale sandbox-browser screenshot` | `gregale sandbox browser screenshot capture` |
| `gregale sandbox-jobs artifact` | `gregale sandbox job artifact get` |
| `gregale sandbox-jobs debug` | `gregale sandbox job debug open` |
| `gregale sandbox-jobs patch` | `gregale sandbox job patch export` |
| `gregale sandbox-jobs rerun` | `gregale sandbox job retry` |
| `gregale sandbox-sessions checkout` | `gregale sandbox session repo import` |
| `gregale sandbox-sessions network-suggestion` | `gregale sandbox session network suggest` |
| `gregale sandbox-sessions network` | `gregale sandbox session network update` |
| `gregale sandbox-sessions preview-token` | `gregale sandbox session token create` |
| `gregale sandbox-sessions stack down` | `gregale sandbox session stack stop` |
| `gregale sandbox-sessions stack up` | `gregale sandbox session stack start` |
| `gregale sandbox-sessions traffic` | `gregale sandbox session traffic list` |
| `gregale sandbox-sessions workspace baseline` | `gregale sandbox session workspace capture` |
| `gregale sandbox-templates build` | `gregale sandbox template publish` |
| `gregale sandbox-tools billing-policy-delete` | `gregale sandbox tool billing-policy delete` |
| `gregale sandbox-tools billing-policy-set` | `gregale sandbox tool billing-policy set` |
| `gregale sandbox-tools billing-policy` | `gregale sandbox tool billing-policy get` |
| `gregale sandbox-tools granted` | `gregale sandbox tool granted list` |
| `gregale sandbox-tools grants` | `gregale sandbox tool grantee list` |
| `gregale sandbox-tools invoice` | `gregale sandbox tool statement export` |
| `gregale sandbox-tools price` | `gregale sandbox tool price set` |
| `gregale sandbox-tools spend-cap-delete` | `gregale sandbox tool spend-cap delete` |
| `gregale sandbox-tools spend-cap-set` | `gregale sandbox tool spend-cap set` |
| `gregale sandbox-volumes delete-file` | `gregale sandbox volume file delete` |
| `gregale sandbox-volumes download` | `gregale sandbox volume file download` |
| `gregale sandbox-volumes files` | `gregale sandbox volume file list` |
| `gregale sandbox-volumes mkdir` | `gregale sandbox volume directory create` |
| `gregale sandbox-volumes move-file` | `gregale sandbox volume file move` |
| `gregale sandbox-volumes upload` | `gregale sandbox volume file upload` |
| `gregale sandbox-volumes versions` | `gregale sandbox volume version list` |
| `gregale secret-group purge-history` | `gregale secret-group version purge` |
| `gregale secrets audit` | `gregale env audit` |
| `gregale secrets check` | `gregale env check` |
| `gregale secrets list` | `gregale env list` |
| `gregale secrets purge-history` | `gregale env version purge` |
| `gregale secrets refs` | `gregale env ref` |
| `gregale secrets requirements` | `gregale env requirement` |
| `gregale secrets rotate` | `gregale env rotate` |
| `gregale secrets set` | `gregale env set` |
| `gregale secrets unset` | `gregale env unset` |
| `gregale stored-workflows event-recover` | `gregale workflow stored event recover` |
| `gregale stored-workflows event-recovery-plan` | `gregale workflow stored event-recovery start --dry-run` |
| `gregale stored-workflows event-recovery-start` | `gregale workflow stored event-recovery start` |
| `gregale stored-workflows failure-policy` | `gregale workflow stored failure policy` |
| `gregale stored-workflows failure-recovery-evidence` | `gregale workflow stored failure-recovery evidence` |
| `gregale stored-workflows failure-recovery-plan` | `gregale workflow stored failure resume --dry-run` |
| `gregale stored-workflows failure-recovery-review` | `gregale workflow stored failure-recovery review` |
| `gregale stored-workflows failure-recovery-reviews` | `gregale workflow stored failure-recovery list` |
| `gregale stored-workflows failure-resume` | `gregale workflow stored failure resume` |
| `gregale stored-workflows failures` | `gregale workflow stored failure list` |
| `gregale stored-workflows live baseline` | `gregale workflow stored baseline` |
| `gregale stored-workflows live gate` | `gregale workflow stored live check` |
| `gregale stored-workflows live suite` | `gregale workflow stored live run` |
| `gregale stored-workflows publish-policy` | `gregale workflow stored policy publish` |
| `gregale stored-workflows recovery-cancel-preview` | `gregale workflow stored recovery cancel --dry-run` |
| `gregale stored-workflows recovery-cancel` | `gregale workflow stored recovery cancel` |
| `gregale stored-workflows recovery-health` | `gregale workflow stored recovery health` |
| `gregale stored-workflows recovery-plan` | `gregale workflow stored recovery run` |
| `gregale stored-workflows recovery-policy-evaluate` | `gregale workflow stored recovery-policy evaluate` |
| `gregale stored-workflows recovery-policy-reviews` | `gregale workflow stored recovery-policy history` |
| `gregale stored-workflows recovery-policy` | `gregale workflow stored recovery-policy get` |
| `gregale stored-workflows recovery-policy` | `gregale workflow stored recovery-policy set` |
| `gregale stored-workflows recovery-preview` | `gregale workflow stored recovery create --dry-run` |
| `gregale stored-workflows recovery-response-apply` | `gregale workflow stored recovery-response apply` |
| `gregale stored-workflows recovery-response-plan` | `gregale workflow stored recovery-response apply --dry-run` |
| `gregale stored-workflows recovery-response-preview` | `gregale workflow stored recovery-response check` |
| `gregale stored-workflows recovery-response-status` | `gregale workflow stored recovery-response status` |
| `gregale stored-workflows recovery-retry-evidence` | `gregale workflow stored recovery evidence` |
| `gregale stored-workflows recovery-retry-plan` | `gregale workflow stored recovery create --job <JOB> --dry-run` |
| `gregale stored-workflows recovery-start` | `gregale workflow stored recovery create` |
| `gregale stored-workflows recovery-suppress` | `gregale workflow stored recovery suppress` |
| `gregale test coverage-trend` | `gregale test coverage report` |
| `gregale test recovery-trend` | `gregale test recovery report` |
| `gregale triggers dlq` | `gregale trigger dlq list` |
| `gregale upload-cache cleanup` | `gregale config upload-cache prune` |
| `gregale usage object-storage` | `gregale bucket usage` |
| `gregale web-agents connect` | `gregale agent connect` |
| `gregale web-agents create` | `gregale agent create` |
| `gregale web-agents knowledge` | `gregale agent knowledge` |
| `gregale web-agents questions` | `gregale agent questions` |
| `gregale web-agents settings` | `gregale agent settings` |
| `gregale web-agents tests` | `gregale agent checks` |
| `gregale web-agents update` | `gregale agent update` |
| `gregale webhooks account rotate-secret` | `gregale webhook account secret rotate` |
| `gregale webhooks rotate-secret` | `gregale webhook secret rotate` |
| `gregale workflows cancel-queued-preview` | `gregale workflow cancel --queued <QUEUED> --dry-run` |
| `gregale workflows cancel-queued` | `gregale workflow cancel --queued` |
| `gregale workflows resume-wait` | `gregale workflow recover` |
| `gregale workflows schedule-history replay-preview` | `gregale workflow schedule replay --dry-run` |
| `gregale workflows schedule-history replay` | `gregale workflow schedule replay` |
| `gregale workflows schedule-history` | `gregale workflow schedule history` |
| `gregale workflows schedules preview` | `gregale workflow schedule simulate` |

## Earlier flags

| Earlier | Now |
|---|---|
| `--environment`, `--scope`, `--stage` | `--env` |
| `--deployment`, `--deployment-id` | `--release` |
| `--after`, `--before` | `--cursor` |
| `--from`, `--start` | `--since` |
| `--to`, `--end` | `--until` |
| `--watch`, `--tail` | `--follow` |

A command keeps its earlier flag where the new spelling could mean something else, such as `--from` naming a source environment rather than a time.

<!-- END GENERATED -->
