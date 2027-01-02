# FaasProductionJourneyFailed

## Meaning

A daily check of production by the `free-plan-journeys` workflow failed. It
runs customer journeys (`tests/journeys`) on the internal Free and Hobby
accounts with the CLI customers install. The `journey` label names the part
that failed, the description lists its failed steps, and `run_url` opens the
run. The alert ends by itself after 25 hours; a failure the next day renews it.

`journey="hobby-plan-sandbox-sync"` is workspace sync: a customer's sync may be
failing or, worse, changing the wrong files.

The alert goes through the control plane. A run that cannot check out the
repository or reach the control plane over SSH sends none and is only red on
GitHub.

## Diagnose

1. Open the run and download its report artifact. `report.md` has each failed
   step with the CLI's answer.
2. "No step failed" means the job stopped earlier or later: the CLI install (is
   the newest `gregale` on npm broken?), the fixture key, the time limit, or a step that must
   pass and was skipped (`not passed: ...`). A skipped step usually means the
   fixture account lost a capability (`docs/runbooks/SandboxBeta.md`). So does
   `no such API route` for a feature that is released per account.
3. Run the same journey from your machine:

   ```
   scripts/e2e-journeys.sh --tier full --run '^TestSandboxSync$'
   ```

   If it passes, run the workflow again (`gh workflow run
   free-plan-journeys.yml`) to tell a passing problem from a lasting one.
4. It began with a release: compare the CLI version in the report and the
   release live on the nodes with the last run that passed.

## Fix

Fix what the step names. For workspace sync see also
`docs/runbooks/FaasSandboxSyncFailing.md`, which covers the server's side.

## Rollback

If a release caused it, roll that unit back. For a fault in the CLI, publish a
fixed CLI: customers keep the broken one until they update.
