# Follow a hosted approval decision

Apply the inbox migration and set `FAAS_AGENT_APPROVAL_INBOX=1`
on API hosts. Hosted job dispatch and stored workflow resume proposals
appear in the personal inbox thread that requested them.

- `gregale_list_approvals` lists requests from the original callback
  and agent key. Pass `next_offset` as `offset` for another page.
- `gregale_get_approval` takes `approval_id` and returns `pending`,
  `approved`, `denied`, `expired` or `consumed`.
- `gregale_watch_approval` takes `approval_id` and delivers one
  decision event tied to the watch's call ID. Request both
  `tool_result` and `event` when issuing the original callback.
  The receipt and watch registration commit together. If delivery is
  interrupted, retry with the same call ID.

The decision can already be available when the watch starts.
The event reports the status captured at delivery admission.
Call `gregale_get_approval` for the latest status. The callback and
key must still be live for the decision to reach the thread.

When you receive `approved`, send the original reviewed arguments
and `approval_id` through the job or workflow request tool with a
new call ID. The request tool checks the approval and the current
resource before it executes.

For a proposal created before the inbox was enabled, replay the
original proposal with the same callback, call ID and arguments
to add it to the inbox.
