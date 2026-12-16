# Save project-local Job defaults

Save a Job name, task count, output filters and image waiting for a project, so
everyday Job commands need fewer arguments, and preview a run before you submit
it.

## Save project-local Job defaults

```bash
gregale job defaults set nightly-report --tasks 1 --results
gregale job defaults show
gregale job run
gregale job results
gregale job run --tasks 3 --results=false
gregale job defaults clear
```

Defaults are stored in `.gregale/jobs.json` at the linked project root, otherwise the Git root, otherwise the current directory. Commands in subdirectories of a linked or Git project use the same defaults. Only the Job name, task count, results and image-wait preferences, and artifact filters are stored; no credentials or environment values. `set` replaces the entire defaults record; omitted task count is unset and omitted `--results` is false. These commands are local and do not require login or modify a remote Job. `clear` is safe to repeat.

`jobs run` fills an omitted Job name, task count, and results preference. Run options apply only to the configured Job, including when its name is explicitly supplied. An explicitly different Job does not inherit task or results defaults. Explicit flags override saved values; input bindings/manifests suppress the saved task count. Use `--results=false` to disable automatic collection. `jobs results` uses the saved Job name when no positionals are provided and saved artifact filters for that Job, and otherwise retains its latest-run and destination defaults. Human output identifies applied defaults and their file. Invalid defaults stop commands before submission; `show` helps inspect them and `clear` removes them. Existing commands work without a defaults file.

## Remember the outputs you normally collect

```bash
gregale job defaults set nightly-report --tasks 1 --results --include '*.csv' --exclude 'debug-*'
gregale job run
gregale job results
gregale job results --include '*.json'
gregale job results --all-artifacts
gregale job run --all-artifacts
```

Saved repeatable `--include`/`--exclude` patterns apply to `jobs results` and to `jobs run` when collection is enabled, only for the configured Job. They also apply when that Job name is explicitly supplied. Any explicit include or exclude replaces **both** saved filter lists, rather than adding to them. `--all-artifacts` ignores saved filters for one invocation; combining it with explicit filters is rejected. It does not enable collection on its own or change saved defaults. Exclusions still take precedence. Effective filters appear in collection/preview JSON and recovery commands, so recovery does not depend on defaults staying unchanged. `defaults show` displays saved filters; `defaults set` replaces the record and omitting filters clears them. Invalid patterns are rejected before saving or making API requests. Existing defaults files without filters remain valid.

## Preview a Job run before submitting

```bash
gregale job run --dry-run
gregale job run nightly-report --tasks 3 --results --dry-run
gregale job run --dry-run --json
```

`jobs run --dry-run` applies local Job defaults and explicit overrides, validates arguments, and shows the effective task selection, run overrides, waiting, results destination, and artifact filters. It requires no login and makes no API requests or file writes. The default destination contains `<run-id>` because no run has been submitted. An explicit destination is inspected without creating it. This preview does not fetch remote Job defaults or readiness, read input manifests, or check account limits. Remote-derived values are marked unknown rather than guessed; input bindings determine the task count when present. Environment values, argument values, and input references are redacted in human and JSON output. JSON contains a sanitized `request_preview`, collection options, and a `dry_run` marker; it is not a submission receipt. Remove `--dry-run` to submit with those options.

## Change one saved Job setting

```bash
gregale job defaults update --tasks 3
gregale job defaults update --results=false
gregale job defaults update --include '*.json'
gregale job defaults update --all-artifacts
```

`defaults update` changes an existing defaults record and preserves omitted settings. A positive `--tasks` replaces the saved task count; `--results=false` disables default collection. Supplying either filter flag replaces both saved include/exclude lists. `--all-artifacts` clears both lists and cannot be combined with explicit filters. An optional Job name changes the selected Job while retaining other saved settings. At least one change must be supplied; missing or invalid defaults are reported without creating or replacing a record. Writes use the same atomic replacement and private file permissions as `defaults set`. The command is local, requires no login, and returns the complete updated record and path with `--json`. Use `defaults set` to replace everything or `defaults clear` to remove the record.

## Remember image waiting for a Job

```bash
gregale job defaults update --wait-ready
gregale job run
gregale job run --wait-ready=false
gregale job defaults update --wait-ready=false
gregale job defaults set nightly-report --tasks 1 --results --wait-ready
```

Saved `--wait-ready` applies to runs of the configured Job when that flag is omitted. Explicit `--wait-ready=false` disables it for one run; other Jobs do not inherit it. `defaults show` and `run --dry-run` display the preference. `defaults update` preserves it when omitted, and `defaults set` resets it to false when omitted. Existing files without `wait_ready` remain valid and default to false. Image timing options can be supplied when saved image waiting is enabled; they are still per-invocation options and must be positive. Disabling waiting while supplying image timing flags is rejected. Status, task, log, info, and results commands do not inherit this run preference. The existing image preparation timeout, cancellation, and single-submission behavior remain unchanged.

## Related

- [Jobs from the CLI](cli-jobs.md), the overview
- [Run a Job and wait for it from the CLI](cli-jobs-run.md)
- [Check that a Job is ready to run](cli-jobs-readiness.md)
- [Inspect Job runs, tasks and outputs from the CLI](cli-jobs-inspect.md)
- [Job run results and artifacts](cli-job-results.md)
- [Recover Job runs](cli-job-recovery.md)
