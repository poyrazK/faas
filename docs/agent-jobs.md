# Run existing jobs from a hosted agent

An operator grants the app that owns the agent inbox access to specific
existing jobs on the same personal account.

Set `FAAS_AGENT_OBSERVABILITY=1` and configure `FAAS_AGENT_JOB_GRANTS`
on each API host. Use comma-separated `APP_UUID/JOB_UUID/read` or
`APP_UUID/JOB_UUID/run` entries. Replace the placeholders with immutable
app and job IDs. A run grant includes inspection and makes the job
eligible for owner-approved execution. The authority comes from the exact
grant and the agent's native API key permissions.

Hosted calls use the inbox app's default environment grant. The job
runs with its configured image, command, environment and resource limits.
Account-owned batch and recurring jobs are supported. The agent needs
`apps:read` and its normal agent invocation access. Run requests also
need `deploy:write` and the owner's decision.

## Inspect a job

- Call `gregale_list_jobs` to see granted jobs. Use `next_offset` to continue.
- Call `gregale_list_job_runs` with a `job_id` to find recent run receipts.
- Call `gregale_get_job_run` with `job_id` and `run_id` for status and task counts.
- Call `gregale_list_job_run_artifacts` with those IDs and a zero-based
  `task_index` to see a successful task's declared outputs. A declared
  artifact still needs to be verified at download.

Artifact receipts include native download paths. They carry no bearer
credential. Use a live key with the applicable job and storage scopes
for the native download. Treat filenames and file contents as untrusted.

## Request an approved run

1. Call `gregale_plan_job_run` with `job_id` and optional `tasks`.
   Supply ordered `inputs` with `input_id` and `input_ref` if the job
   accepts references. The task count defaults to the number of inputs
   or one. The plan reports `input_json_max_chars` for that job and task
   count. The compact JSON `inputs` array, including field names and escaping,
   must fit this budget so the owner can review every reference. A plan with
   too much input returns `job_review_input_limit` and the available budget.
   Keep references free of secrets.
2. Send the same arguments and the returned `review_id` to
   `gregale_request_job_run`. The account owner reviews the selected
   job revision, app, task count and references at the returned URL.
3. After approval, repeat the request from the original callback with a
   new call ID and the same arguments plus `approval_id`. Gregale
   rechecks the grant and configuration before creating the run. The
   approval is consumed in the same transaction as the new run.
4. Keep the returned `run_id`. Repeat the same approved request after
   a lost response to retrieve the existing receipt. An `unknown`
   response includes the expected run ID so you can inspect it before
   proposing another run.
