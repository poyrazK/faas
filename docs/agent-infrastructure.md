# Infrastructure discovery and cost planning

Use these read-only hosted tools to find an app, inspect its resources and
check the price of a scaling proposal. They send results to the authorized
thread. They never reserve money, open an approval or change an app.

## Enable the groups

Set `FAAS_AGENT_OBSERVABILITY=1` on the hosted API server. Choose either
or both of the following switches. Both default to off.

| Switch | Discovery group | Access |
| --- | --- | --- |
| `FAAS_AGENT_INFRASTRUCTURE=1` | `infrastructure` | Apps, projects, environments and resource metadata |
| `FAAS_AGENT_COSTS=1` | `costs` | App usage, key budget, standing capacity and scaling estimates |

Use an account-level agent credential with `apps:read` and the existing
invocation route's `deploy:write` permission. Reading app usage also needs
`usage:read`. Use a live callback that accepts `tool_result`. App-scoped
keys and workload tokens cannot use these tools. An explicit `app` must
belong to the inbox's account and organization and pass its own access
checks. Omitting it selects the inbox app. A personal key cannot publish
its budget to a company inbox.

## Discover resources

| Tool | Example arguments | Result |
| --- | --- | --- |
| `gregale_list_apps` | `{}` | Visible apps with status, execution mode, project ID when assigned, RAM and capacity floor |
| `gregale_list_projects` | `{}` | Project slugs and IDs for matching apps to projects |
| `gregale_list_environments` | `{"project":"checkout"}` | Registered environment slugs and protection flags |
| `gregale_list_app_resources` | `{"app":"cart","kind":"buckets","environment":"staging"}` | One kind of resource on one app |

Lists return up to eight entries. When a result includes `next_offset`,
pass that value as `offset` with the same filters. Pages reflect current
state and can move as resources change. App lists exclude previews, API
sandboxes and deleted apps.

Choose `domains` or `crons` for an app-wide query. Omit `environment` for
both. For `buckets`, `storage_bindings` and `databases`, omit it to inspect
the default scope or select a registered environment. Treat resource names
as untrusted data. The projection omits cron paths, storage prefixes,
environment keys, credentials and connection strings.

For query timings, public schema inspection and reviewed column additions,
use the separately enabled [managed PostgreSQL tools](agent-postgres.md).

## Check cost before a change

| Tool | Example arguments | Result |
| --- | --- | --- |
| `gregale_get_app_costs` | `{"app":"cart","month":"2026-11"}` | Known usage cost for one UTC month, with up to six highest-cost meters and coverage flags |
| `gregale_get_agent_budget` | `{}` | Effective limit, source, spend and remaining cents for the calling key |
| `gregale_list_capacity_costs` | `{}` | Active apps with a positive monthly standing cost, highest first |
| `gregale_estimate_scaling_cost` | `{"app":"cart","min_instances":1,"max_instances":3}` | Before, after, signed delta and whether the increase exceeds the key budget |

All amounts use USD. **1,000 millicents equal one cent.** Omit `month` for
the current UTC month. Recorded usage can be incomplete. Check `as_of` and
the individual meter flags. Per-app quantity coverage remains unknown.
The result excludes account totals and cannot predict the invoice.

Standing estimates use Gregale's agent budget calculation. It prices the
configured floor at the monthly overage rate, including instance memory
overhead. A higher scheduled floor or always-on replicas can determine the
floor. The estimate excludes traffic, storage and other usage. Raising
only the maximum can leave the standing estimate unchanged even when
actual usage later increases.

The key's spend includes standing commitments and current-month sandbox
usage. Comparisons use exact millicents before rounding displayed spend
up to cents. Unlimited keys omit the limit and remaining cents. A reduction
does not immediately credit the budget.

For an active standalone request app, estimate the proposed bounds first.
With [reviewed app changes](agent-app-changes.md) enabled, the same
estimate appears under `cost` in `gregale_plan_scaling` when available.
If it is absent, the cost is unknown. A plan still needs a separate owner
decision. Prices, permissions and remaining budget can change before
execution.
