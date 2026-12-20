# Schedule database functions on a Data API

Call a database function on a schedule, such as deleting expired sessions every
night or rolling up yesterday's orders, without another app. A job calls one
function your API exposes, with fixed arguments:

1. Write the function in a migration, in an exposed schema, with a policy
   that lets jobs do the work:

   ```sql
   create policy jobs_clean_sessions on api.sessions for all
     using (current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access' = 'cron');

   create function api.delete_expired_sessions(days int default 30)
   returns int language sql as $$
     with gone as (
       delete from api.sessions where expires_at < now() - make_interval(days => days) returning 1
     ) select count(*)::int from gone
   $$;
   comment on function api.delete_expired_sessions(int) is '@gregale:rpc';
   ```

2. Schedule it, try it, and check its runs:

   ```sh
   gregale data-api cron add shop-data cleanup --call api.delete_expired_sessions \
     --schedule "0 3 * * *" --args '{"days":30}' --alert ops-email
   gregale data-api cron run shop-data cleanup    # now, and wait for the outcome
   gregale data-api cron runs shop-data cleanup   # outcome, duration, error
   gregale data-api cron list shop-data
   gregale data-api cron remove shop-data cleanup
   ```

- **Who the job is.** A job is not the owner. It runs as the API's login role
  with the claims `gregale_access = 'cron'` and `gregale_cron_job = 'cleanup'`,
  and with `sub` only when you add `--as USER`. Policies written for users
  match nothing for a job without `--as`, so give jobs their own policy on
  the claim, as above. The function must be an API RPC (`@gregale:rpc`, not
  `security definer`), like any function the API calls.
- **Schedules.** `--schedule` takes 5 cron fields; `--timezone` an IANA name
  (default UTC). Each job is one cron on the Data API app, so it counts toward
  your plan's crons (the Free plan has none), skips a run while the previous
  one is still going, and wakes a parked API.
- **One call, within the request deadline.** A job is one call of 15 seconds
  at most. Batch long work (delete 10,000 rows per run) and run it more often.
  The function's result is summarized in the API's log (`route: jobs`): an
  array becomes its row count.
- **Failures.** A run fails when the function raises or the API cannot run it
  (no such job, or a function the API does not expose). `--alert CHANNEL`
  (a notification channel's id or name, from `gregale alert channel create`) sends an
  alert after `--alert-after N` failed runs in 24 hours (default 1); `--alert
  off` removes it. Replaying a failed run (`gregale invocation get --replay
  INVOCATION_ID`) runs the job again with its current definition: once, like
  the run itself, and counted toward `--alert-after`. A removed or disabled
  cron's run is not replayed. Only replays of the job's own cron runs run it.
- **Changing a job.** Rerun `cron add` with the same job name. The definition
  is a sealed app secret (`DATA_API_JOB_<JOB>`), so the API restarts to read
  it, or reads it on its next wake when parked. Jobs need a runtime from
  this release; `gregale data-api deploy` upgrades it.

## Related

- [Data API](data-api.md): the everyday tasks.
- [React to row changes with change hooks](data-api-change-hooks.md): run work
  when data changes instead of on a schedule.
- [Operating a Data API](data-api/operations.md): health and diagnostics.
- [Recovery and background workflows](data-api/workflows.md#background-imports-and-snapshot-exports):
  longer work as a scheduled Gregale Job.
