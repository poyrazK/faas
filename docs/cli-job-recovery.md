# Recover Job runs

When a Job run fails or its result is uncertain, recover it from the terminal: read the failed tasks' logs, preview a retry, replay or cancellation, and resume from a saved run record.

## Guides

- [Preview a Job retry, replay or cancellation](cli-job-recovery-preview.md)
- [Find unsuccessful Job tasks and their logs](cli-job-recovery-unsuccessful.md)
- [Resume a saved Job run](cli-job-recovery-resume.md)
- [Preview changes to saved CLI settings](cli-job-recovery-settings.md)

## Preview saved Job defaults offline

`job defaults set` and `update` accept `--dry-run` to show the destination file
and the current and proposed settings before saving. See [Preview saved Job
defaults
offline](cli-job-recovery-settings.md#preview-saved-job-defaults-offline).

### Unset the saved task count

`job defaults update --clear-tasks` unsets only the saved task count. See
[Unset the saved task
count](cli-job-recovery-settings.md#unset-the-saved-task-count).

### Edit saved artifact filters

`--add-include`, `--remove-include`, `--add-exclude` and `--remove-exclude` edit
saved artifact filters one pattern at a time. See [Edit saved artifact
filters](cli-job-recovery-settings.md#edit-saved-artifact-filters).

### Preview the next run from saved defaults

Saved Job defaults print a copyable run-preview command after `set`, `update`
and `show`. See [Preview the next run from saved
defaults](cli-job-recovery-settings.md#preview-the-next-run-from-saved-defaults).

### Preview clearing saved defaults

`job defaults clear --dry-run` shows what removing the saved defaults would
change. See [Preview clearing saved
defaults](cli-job-recovery-settings.md#preview-clearing-saved-defaults).

### Rename a context preset

`config preset rename` renames a context preset offline and keeps its targets.
See [Rename a context
preset](cli-job-recovery-settings.md#rename-a-context-preset).

### Copy a context preset

`config preset copy` duplicates a preset's project, app and environment
selection without applying it. See [Copy a context
preset](cli-job-recovery-settings.md#copy-a-context-preset).

### Preview deleting a context preset

`config preset delete --dry-run` shows the preset and its file before
deleting. See [Preview deleting a context
preset](cli-job-recovery-settings.md#preview-deleting-a-context-preset).

### Copy a saved log view

`logs views copy` duplicates a saved log view so you can change only the copy.
See [Copy a saved log view](cli-job-recovery-settings.md#copy-a-saved-log-view).

### Preview deleting a saved log view

`logs views delete --dry-run` shows the view's filters and storage path before
deleting. See [Preview deleting a saved log
view](cli-job-recovery-settings.md#preview-deleting-a-saved-log-view).

## Explicitly run the saved Job

`job run --saved-job` uses the Job name and settings saved with `jobs defaults`.
See [Explicitly run the saved
Job](cli-job-recovery-resume.md#explicitly-run-the-saved-job).

## Resume the most recently recorded saved Job run

`job resume --saved-job --latest` follows the most recently recorded run of the
saved Job; add `--logs` or `--results`. See [Resume the most recently recorded
saved Job
run](cli-job-recovery-resume.md#resume-the-most-recently-recorded-saved-job-run).

### Preview workflow recovery

`workflow recover --run UUID --dry-run` previews workflow recovery offline. See
[Preview workflow recovery](cli-job-recovery-resume.md#preview-workflow-recovery).

## Open the saved Job overview directly

The saved Job overview shows the effective profile and API endpoint, and where
each setting came from. See [Open the saved Job overview
directly](cli-job-recovery-resume.md#open-the-saved-job-overview-directly).

## Fix missing saved-Job settings

`defaults` without a subcommand shows the saved settings for Jobs, workflows,
logs and secrets, and names what is missing. See [Fix missing saved-Job
settings](cli-job-recovery-settings.md#fix-missing-saved-job-settings).

## Keep collection recovery on the selected profile

Commands that continue a result collection keep the effective `--profile`. See
[Keep collection recovery on the selected
profile](cli-job-recovery-resume.md#keep-collection-recovery-on-the-selected-profile).

## Inspect unsuccessful retained attempts

Commands for inspecting retained attempts keep the effective `--profile`, so
copying them never switches profile. See [Inspect unsuccessful retained
attempts](cli-job-recovery-unsuccessful.md#inspect-unsuccessful-retained-attempts).

## Read logs for all unsuccessful Job tasks

`job logs` without a task index shows the current logs of every unsuccessful
task. See [Read logs for all unsuccessful Job
tasks](cli-job-recovery-unsuccessful.md#read-logs-for-all-unsuccessful-job-tasks).

## List all unsuccessful Job tasks

`job tasks --unsuccessful-only` lists failed, timed-out, out-of-memory and
cancelled tasks across all pages. See [List all unsuccessful Job
tasks](cli-job-recovery-unsuccessful.md#list-all-unsuccessful-job-tasks).

## Complete explicit Job recovery targets

`jobs tasks`, `jobs logs` and `jobs attempts` complete Job names and recorded
run IDs with Tab, offline. See [Complete explicit Job recovery
targets](cli-job-recovery-unsuccessful.md#complete-explicit-job-recovery-targets).

## Preview Job cancellation

Output for queued and running runs offers an exact-run cancellation preview
with `--dry-run`. See [Preview Job
cancellation](cli-job-recovery-preview.md#preview-job-cancellation).

## Preview a single task retry

A blocked retry or replay preview names the next command to run. See [Preview a
single task retry](cli-job-recovery-preview.md#preview-a-single-task-retry).

## Preview a Job replay without starting it

Output for failed or dead-letter runs offers a replay preview pinned to that
run. See [Preview a Job replay without starting
it](cli-job-recovery-preview.md#preview-a-job-replay-without-starting-it).

## Check saved Job recovery readiness

`job defaults show` reports whether the saved Job has a recorded run that is
ready to recover. See [Check saved Job recovery
readiness](cli-job-recovery-resume.md#check-saved-job-recovery-readiness).
