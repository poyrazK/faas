# Human-approved app changes

Use these hosted tools to stage a release, change autoscaling bounds or
edit one public environment variable. Each operation has a read-only plan
and a separate request. A person must approve each exact change, including
when an agent key has standing permissions.

## Enable the tools

On the API server, enable the hosted agent service and set
`FAAS_AGENT_OBSERVABILITY=1` and `FAAS_AGENT_APP_CHANGES=1`. Both are
off by default. The `app-changes` group adds four tools. Rollback has its
[own switch and approval](agent-incident-response.md).

With [cost tools](agent-infrastructure.md) enabled, a scaling plan can
include a `cost` estimate. Missing cost means unknown. An estimate does
not reserve funds or change the approval requirements.

For the two `env-changes` tools, set a comma-separated list of public
variable names, for example `FAAS_AGENT_PUBLIC_ENV_KEYS=LOG_LEVEL,FEATURE_BANNER`.
This list applies across the server. Leave it unset to keep both environment
tools disabled. Allow only keys whose proposed values can appear in an
inbox, on the approval page and in approval notifications and webhooks.
Existing values are never returned. Use the secrets workflow for credentials.

These tools require a personal, account-level agent key with `apps:read`
and `deploy:write`. Environment changes also require `env:write`.
Use a live callback accepting `tool_result`. The app defaults to the one
hosting the inbox. An explicit `app` must be in the same account and
organization. The target must be an active standalone personal app.
Project environments, previews, API sandboxes and workload tokens are
excluded. Plan limits and app permissions still apply.

## Choose a plan

| Read-only plan | Request and resume | Example arguments |
| --- | --- | --- |
| `gregale_plan_deployment` | `gregale_request_deployment` | `{"app":"checkout","image":"registry.example/checkout@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}` |
| `gregale_plan_scaling` | `gregale_request_scaling` | `{"app":"checkout","min_instances":1,"max_instances":3}` |
| `gregale_plan_env_change` | `gregale_request_env_change` | `{"app":"checkout","action":"set","key":"LOG_LEVEL","value":"info"}` |

- **Deployment** stages an immutable image at zero traffic on a request
  app. The account needs verified email and a plan supporting traffic
  splitting. The full image reference must fit within 180 bytes. Mutable
  tags, traffic overrides, deploy-time overrides and freeze exceptions are
  rejected. Use [release tools](agent-release-tools.md) for a separately
  approved promotion.
- **Scaling** requires the latest deployment to be the only one serving
  the request app. Supply integer bounds with a nonnegative minimum and a
  positive maximum. The maximum must be at least the minimum. Existing
  targets, schedules and cooldowns are preserved. Missing cooldowns use
  the CLI defaults of 5 seconds for scale-out and 60 seconds for scale-in.
  Increasing capacity can increase cost.
- **Environment** sets or deletes a single allowed key in the default
  scope using a revision-checked batch. For deletion, use
  `{"app":"checkout","action":"delete","key":"FEATURE_BANNER"}`.
  Omit `value` for deletion. A set value is a public string of up to
  64 characters, beginning with an ASCII letter or digit, followed by
  letters, digits or `_ . + -`. Secret-like patterns are rejected.
  The native batch rules prevent replacing a secret with a plain variable.
  The first write records a baseline before the applied revision. If an
  app already has settings without a revision history, the first request
  records only the baseline and returns a conflict. Plan again against
  that revision and obtain a new approval.

## Approve and apply

1. Send the plan arguments to the selected plan tool and inspect its
   `summary`. A plan returns a `review_id` bound to the inputs and
   relevant current state. It creates no approval or mutation.
2. Use a new RAP call ID with the corresponding request tool. Send the
   same arguments plus `review_id`. Give the returned `review_url` to the
   owner. Check the app, action and exact proposed values before approving.
3. After review, use another new call ID, the same tool, agent key, callback,
   app, inputs and `review_id`. Include `approval_id` from the receipt.
   A pending, denied or expired request cannot execute. The decision expires
   within 30 minutes or at callback expiry, whichever comes first.
4. Gregale checks the plan again before consuming the approval. On
   `review_changed` or a native conflict, review the latest state and make
   a new plan. A proposal replay with the original call ID only recovers
   the receipt. A consumed approval can only inspect the outcome.

A deployment result of `accepted` gives a submission attempt ID and a
deployment ID. Check build progress before promotion. An environment
result of `applied` includes its revision. Scaling reports `bounds_match`
when a fresh read confirms the requested bounds. This does not establish
which writer last set them or that replicas have started. If status is
`unknown`, inspect the app and any native receipt first. Never make a
new proposal solely to retry an uncertain change.
