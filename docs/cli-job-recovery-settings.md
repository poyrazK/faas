# Preview changes to saved CLI settings

Preview changes to saved Job defaults, context presets and saved log views
before writing them, and find which saved settings are missing.

## Preview saved Job defaults offline

```bash
gregale job defaults set nightly-report --tasks 4 --results --dry-run
gregale job defaults update --tasks 3 --dry-run
```

Both `set` and `update` support offline previews before saving. Output includes
the absolute destination path and current/proposed Job name, task count, results
preference, image-wait preference, and artifact filters. `set` proposes a complete
replacement; `update` preserves omitted settings and still requires valid saved
defaults. Normal validation applies, including positive explicitly supplied task
counts and valid artifact filters.

Preview never creates a directory, writes a file, queries the API, or submits a
Job. Missing defaults can be previewed with `set`. Malformed, oversized (64 KiB),
symlink, or directory defaults are rejected so the before/after remains accurate;
normal `set` can still replace a malformed regular declaration. Matching settings
report no change. JSON includes `path`, `dry_run: true`, `changed: false`,
`would_change`, `before_saved`, `before` (null if absent), and `after`.

### Unset the saved task count

Unset only the saved task count with
`gregale job defaults update --clear-tasks --dry-run`, then remove `--dry-run`
to save. The Job name, results preference, image-wait preference, and artifact
filters remain unchanged unless explicitly updated in the same command.
Unset means no saved task-count override; it does not force zero tasks on a run.
`--clear-tasks` is supported on `update` only and conflicts with any explicit
`--tasks` value. Explicit `--clear-tasks=false` does not clear the count and
requires another update operation. Already-unset counts preview as no change.

### Edit saved artifact filters

Edit saved artifact filters incrementally with repeatable `--add-include`,
`--remove-include`, `--add-exclude`, and `--remove-exclude` flags on
`jobs defaults update`. For example:

```bash
gregale job defaults update --add-include '*.csv' --dry-run
gregale job defaults update --remove-exclude 'private*' --dry-run
```

Existing filters and other defaults are preserved. Additions append in input
order and skip duplicates. Removals match the exact saved pattern, not artifacts
matching that glob, and remove all occurrences. Unknown removals, malformed
patterns, and adding/removing the same pattern fail without writing. Incremental
edits conflict with replacement `--include`/`--exclude` and `--all-artifacts`.
Both lists can be edited together; a failure in either prevents the entire save.
Use `--dry-run` to inspect the complete proposed defaults before saving. Removing
all includes permits all artifact names subject to remaining excludes; removing
all excludes stops filtering artifacts out by those patterns. No API calls or
run submissions are made.

Shell completion for `jobs defaults update --remove-include <TAB>` and
`--remove-exclude <TAB>` suggests exact saved patterns from the corresponding
list, including inline `--remove-include=PATTERN` / `--remove-exclude=PATTERN`.
Suggestions are sorted, deduplicated, prefix-filtered, and omit patterns already
selected for removal from that same list. A removal in the other list does not
hide the pattern. The existing shell hooks escape spaces and glob characters.
Patterns containing tabs or line breaks are omitted. Missing, malformed,
oversized, or unsafe defaults produce no suggestions or remote fallback. This
is offline, does not change files, and follows inherited project-root defaults.
Reload your generated shell completion script to use it.

### Preview the next run from saved defaults

Saved Job defaults now show the next run-preview step after `set`, `update`, and
`show`. When a positive task count is saved, output includes a copyable,
profile-preserving `gregale --profile PROFILE jobs run JOB --dry-run` command.
It uses the defaults saved in this checkout, including results, image-wait, and
artifact preferences. Generating this guidance is offline. Executing the run
preview may query API metadata but does not submit a Job.

If tasks are unset, output explains that a positive task count or explicit input
bindings are required and labels `--tasks N` as a template. It does not invent a
task count or present an incomplete command as ready to run. JSON preserves
`defaults` and `path` and adds `next_step`, containing `preview_command` or
`preview_command_template`, `needs_task_count_or_inputs`, and `note`. These
commands use POSIX shell quoting. Unsaved defaults previews continue to show
proposed settings without claiming they are active defaults.

### Preview clearing saved defaults

Preview removal with `gregale job defaults clear --dry-run`. It shows the
absolute file path, saved settings, and the effect on omitted Job selectors,
task/results/image-wait preferences, and artifact filters. Missing defaults
report nothing to clear and exit successfully, without creating directories.
The preview makes no writes, API requests, or run submissions.

An existing declaration must be valid, regular, nonsymlink, and within 64 KiB
so its contents can be accurately summarized. Malformed or unsafe files fail
without removal. Normal `clear` remains available for removing malformed local
defaults. JSON includes `dry_run: true`, `changed: false`, `cleared: false`,
`would_change`, `before_saved`, `before`, `after: null`, `path`, and `effects`.
Without `--dry-run`, the existing clear behavior and JSON receipt are preserved.

## Rename a context preset

Rename a context preset offline with
`gregale config preset rename staging staging-eu`. It preserves the preset's
project/app/environment targets and all other presets without applying or
changing the active context. Unknown sources, invalid or identical names, and
existing destinations are rejected without changes. Malformed/unsafe stores
fail through the existing guarded reader. The store is re-read before the
private atomic write to detect intervening changes.

The receipt includes `from`, `to`, `preset`, absolute `path`,
`active_context_changed: false`, and a profile-preserving `inspect_command`
using the new name. Source-name tab completion is available; destination names
remain user-chosen. No API queries, credential changes, or prompts are involved.

## Copy a context preset

Create a similar preset without applying it first:

```bash
gregale config preset copy staging staging-eu
gregale config preset update staging-eu --env staging-eu --dry-run
```

Copy preserves the source preset, duplicates its complete project/app/environment
selection, and leaves all other presets and the active context unchanged. It
uses the same offline validation, re-read checks, private atomic writer, and
64 KiB/100-name limits as preset management. Identical/invalid names, missing
sources, existing destinations, malformed/unsafe stores, and limit overflow
fail without changes. No API calls or prompts occur during copy; a subsequent
named-target update uses its existing read-only remote validation.

Source-name completion is available; new names remain user-chosen. Copy and
rename receipts include `operation` and `source_preserved` in addition to
`from`, `to`, `preset`, `path`, `active_context_changed`, and `inspect_command`.
Copy reports `source_preserved: true`; rename reports false.

## Preview deleting a context preset

Preview a preset deletion with
`gregale config preset delete staging --dry-run`. It displays the preset's
project/app/environment selection and absolute source file, confirming that
active context and other presets would remain unchanged. `--dry-run` can appear
before or after the name. Unknown names, invalid arguments, and malformed or
unsafe stores fail without writes. The store is re-read to check for changes
before preview or deletion. No API requests or prompts are involved.

JSON previews include `name`, `preset`, `path`, `dry_run: true`,
`changed: false`, `would_change: true`, and `active_context_changed: false`.
Normal deletion and its `deleted`/`path` receipt remain available by omitting
`--dry-run`. Preview does not remove a preset, create directories, or update
active targets.

## Copy a saved log view

Copy a saved log view with `gregale logs views copy errors checkout-errors`,
then adjust only the copied view with `logs views update`. Copy preserves the
source and every saved filter: source, relative window, latest-error selector,
route/status/limit, and runtime filters/follow preferences. Route edits remain
limited to HTTP views; copying does not convert a runtime view to HTTP.
Existing destinations, identical/invalid names, missing sources, and malformed
or symlink stores are rejected without changes. Copy is offline, re-reads the
store before the private atomic save, and does not query logs or change targets.

Source-name completion is available; destination names remain user-chosen.
Receipts include a profile-preserving `run_command` for the new name. Copy and
rename also report `operation` and `source_preserved`, alongside their existing
`from`, `to`, `view`, and `path` fields. Copy reports true and rename false.

## Preview deleting a saved log view

Preview saved log-view deletion with
`gregale logs views delete checkout-errors --dry-run`. It shows the view's
source type, filters, and absolute storage path, while confirming that other
saved views would remain unchanged. The flag can appear before or after the
name; name completion also supports the flag-before-name form.

Unknown/invalid names, malformed or unsafe stores, and invalid arguments fail
without deleting anything. The store is re-read before preview or normal
deletion to detect intervening edits. Preview makes no writes, directory
creations, API requests, or log queries. JSON includes `name`, `view`, `path`,
`dry_run: true`, `changed: false`, `would_change: true`, and
`other_views_changed: false`. Omitting `--dry-run` retains normal deletion and
its existing `deleted` receipt.

## Fix missing saved-Job settings

Across Jobs, Workflows, logs, and secrets, running `defaults` without a
subcommand uses the existing `show` behavior. These commands inspect local
settings without API requests or writes, preserving each command's saved-state
output, missing-settings behavior, and validation errors. For example, use
`gregale workflow defaults`, `gregale logs defaults`, or
`gregale secrets defaults`; add `--help` for command help.

Run `gregale job defaults` to inspect saved Job settings and recovery guidance.
It also shows how to save a Job when no settings exist, using the same local,
read-only behavior as `jobs defaults show`. Use `jobs defaults --help` for help.

Use Tab after `gregale job defaults set` or `gregale job defaults update` to
suggest locally recorded Job names on the current profile/API. Task counts and
artifact-filter values remain separate from the name position. Existing
`update --remove-include`/`--remove-exclude` saved-pattern completion still works.
Job-name suggestions require neither saved preferences nor API access and make
no writes; manually typed names are still supported. Update itself continues to
require valid existing preferences.

If a saved-Job shortcut has no preferences file, its error now says `No saved
Job`, shows the resolved defaults path, and offers two examples: supply a Job
to the current command, or save one with `jobs defaults set my-job`. Replace
`my-job` with your actual Job name. Examples pin the effective profile. Task
shortcuts retain the selected task index, and retry/replay examples use
`--dry-run` so they preview rather than submit recovery.

This covers runs, status, wait, results, tasks, attempts, logs, retry, and replay.
The error stays nonzero, JSON remains a stderr problem, and no example is run
automatically. Invalid or unreadable preference files keep their existing
errors. Explicit Job targets keep their behavior, and `jobs defaults show`
continues to report a successful empty saved state. No directories, preferences,
records, or API requests are created by this guidance.

## Related

- [Recover Job runs](cli-job-recovery.md), the overview
- [Resume a saved Job run](cli-job-recovery-resume.md)
- [Preview a Job retry, replay or cancellation](cli-job-recovery-preview.md)
- [Jobs from the CLI](cli-jobs.md)
- [Job run results and artifacts](cli-job-results.md)
