# Save and reuse a hosted agent’s workspace

Use `gregale_sandbox` to prepare a workspace once and try several approaches
in separate sandboxes. A checkpoint saves the files under `/workspace`.
It remains available to the same account, endpoint and conversation thread
after the source sandbox closes, until the archive expires or is deleted.

## Try two implementations

Send each object as the arguments of one `gregale_sandbox` call. Wait for
the tool result before using an ID. Replace `SESSION` and `CHECKPOINT`
with the returned IDs.

1. Start a session and write a file. The open result contains `session_id`.

   ```json
   {"action":"open","network":"none"}
   ```

   ```json
   {"action":"write_file","session_id":"SESSION","path":"answer.txt","content":"baseline"}
   ```

2. Save the workspace. The result contains `checkpoint_id`, `bytes`,
   `entry_count`, `sha256` and `expires_at`. Wait for any background
   writers to finish before taking a checkpoint.

   ```json
   {"action":"checkpoint","session_id":"SESSION"}
   ```

3. Invoke the following call twice with **different tool call IDs**. Each
   result contains its own `session_id` and a listing of the restored files.
   Retrying the same tool call reuses the original session.

   ```json
   {"action":"fork","checkpoint_id":"CHECKPOINT"}
   ```

4. Write `variant A` to `answer.txt` in the first copy. Read the file in
   the second copy. It still contains `baseline`. Close each session when
   finished.

   ```json
   {"action":"close","session_id":"SESSION"}
   ```

## Continue later

`list_checkpoints` returns up to eight ready checkpoints, newest first.
If the result includes `next_before`, pass its value as `before` to read the
next page. An empty list means there are no available checkpoints on that
page.

```json
{"action":"list_checkpoints"}
```

`restore` starts a fresh sandbox with the selected files. It accepts the
same runtime settings as `open`, including one of `preset`, `image` or
`template`, plus `network`, `ram_mb` and `lifetime_s`. Omitted settings use
the normal open defaults. To preserve the source runtime selection, RAM
and network mode, use `fork` instead. A template or image reference is
resolved again at admission.

```json
{"action":"restore","checkpoint_id":"CHECKPOINT","network":"none","ram_mb":1024}
```

## What carries over

Both operations leave the source session and checkpoint intact. Each new
sandbox has its own writable workspace. Processes, VM memory, changes
outside `/workspace` and brokered credentials stay behind. **Any secrets
written to files inside `/workspace` can be copied.** Keep them out of
the workspace. Treat restored files as untrusted input.

Capture follows earlier queued actions. Normal action limits, workspace
archive limits, snapshot storage quota and retention apply. Each copy
uses the account’s sandbox capacity. If a checkpoint is unavailable,
list the current thread’s checkpoints again. An ordinary account snapshot
ID cannot stand in for an agent checkpoint.
