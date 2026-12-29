---
name: roll-back
description: Roll a Gregale app back to an earlier release, or undo changes this agent made, after showing the user exactly what will change. Use when the user asks to roll back, revert or undo a Gregale deployment or change.
---

# Roll back a Gregale app

A rollback changes the release serving production traffic. Always show the
user the plan and wait for their confirmation before applying it.

## 1. Choose the release

To go back to the previous release, don't pick one from the deployment list.
The next-lower revision is not always the one that served before: an earlier
rollback may have moved traffic off it. Leave out `target_deployment_id` in
step 2, and Gregale chooses the release that served before the current one.

Only when the user wants a different release, call
`gregale_list_app_deployments`, show the candidates with their times, and ask
which one to restore.

## 2. Review the plan

Call `gregale_plan_rollback` with the app and a short `reason`. Add
`target_deployment_id` only for a release the user chose. Tell the user which
release serves now and which will serve after the rollback. If
`traffic_effect` has a warning about the target, tell them that too. Then ask
them to confirm.

## 3. Apply and follow it

1. After the user confirms, call `gregale_apply_rollback` with the plan's
   `plan_id`. After an unclear error, retry with the same `plan_id`.
2. When a tool returns `approval_required`, tell the user a person must
   approve it in Gregale, call `gregale_wait_for_approval` with the
   `approval_id`, and follow its recovery.
3. Follow progress with `gregale_get_rollback` until it finishes or reports
   a blocker, then check the app with `gregale_get_health`. When the user
   said what the restored app should return, check that as well.

If the rollback is blocked because the serving release changed since the
plan, review a new plan; do not force it.

## Undo this agent's own changes

To undo changes this agent made, call
`gregale_plan_undo`, show the user what each undo will do, then call
`gregale_apply_undo` with the `plan_digest`. A person must approve every
undo in Gregale.
