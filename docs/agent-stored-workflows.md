# Diagnose and resume stored workflows from a hosted agent

Set `FAAS_AGENT_OBSERVABILITY=1` and `FAAS_AGENT_STORED_WORKFLOWS=1` on
API hosts. A personal agent key with `apps:read` can inspect the
production workflows of the app that owns its inbox. Run history
covers account-owned runs pinned to a retained default deployment.
Use the native workflow commands for tenant runs, staging, and
legacy runs without a deployment pin.

- Call `gregale_list_stored_workflows` to discover workflow names and
  publication status.
- Call `gregale_list_stored_workflow_runs` with `workflow_name` and
  optionally `status`. Query `failed` and `dead` separately.
- Call `gregale_diagnose_workflow_run` with `run_id` for the wait
  reason, step states and resume blockers.

Follow `next_offset` for further pages. Diagnostic receipts contain
step metadata and stable reason codes. Inputs, outputs, attempt error
text and credential values stay in the native workflow surface.

## Request a single continuation

Enable `FAAS_AGENT_WORKFLOW_RESUME=1` on the API hosts. The key also
needs `deploy:write` and the account owner decides in the dashboard.

1. Call `gregale_plan_workflow_resume` with `run_id`. The response
   shows which steps would reopen and which saved states would be
   preserved. Use `next_offset` to see the rest of the preview.
2. Send `run_id`, `expected_resume_count` and `review_id` to
   `gregale_request_workflow_resume` and show the returned review URL
   to the owner. The dashboard shows the full step lists.
3. After approval, send the same arguments and `approval_id` from
   the original callback with a new call ID. A changed plan needs a
   new review. When accepted, keep the run ID and resume number.
4. After a lost response or an `unknown` result, use a fresh call ID
   with the same approved arguments to retrieve the receipt. Inspect
   the current run before requesting another continuation.

Read [native workflow diagnostics](stored-workflows-diagnose-run.md)
for queue reasons and admission blockers.
