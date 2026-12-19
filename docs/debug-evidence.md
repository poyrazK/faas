# Open the evidence behind an incident

A saved incident records where to look first, and a failed check can keep
the exact request and release changes behind it. These commands open that
evidence, save it next to the check it explains, and retry reads that
failed. Most of them run offline from an incident directory or an archive.

## Where to look first

Before the first recovery check, `debug start` and `debug status` show
**Where to look first** when the capture has an investigation lead. For
recurring 5xx, the lead summarizes the sampled failures and can link to
an exact retained request. For a latency regression, it can link to a
retained slow request or the saved comparison of the affected releases.
With `--json`, read `investigation.kind`, `investigation.reason`,
`investigation.summary`, and any `investigation.command`. For sampled
failures, `investigation.samples` gives the selected, examined, and
matching counts when available, plus flags for incomplete or mixed evidence.

## Open the lead

Use `debug investigate` to open the exact request or release comparison
recorded in that lead. Use `--latest` for the linked app and environment, or
choose a saved directory directly. The latest selector accepts the same
`--app`, `--env`, and `--root` options as `debug incident advance`.

```sh
gregale debug investigate --latest
gregale --json debug investigate --incident-dir checkout-incident
```

The JSON receipt contains the selected `incident_dir`, any saved
`investigation`, and a `result`. With status `available`, read
`result.request` or `result.release_diff`. The status `evidence_expired`
means the request evidence has aged out, and the saved lead is still
included. When the capture has matching details, the command shows them
under **Saved evidence**. In JSON, `result.saved_evidence` includes
`captured_at`, the route, and any saved request timings or route failure
sample counts. Request details come from the exact request in the lead.
Route failure counts describe the sampled group, including any recorded
gaps. The status `no_action` means the saved capture lacks an exact
action or the scope needed to open it.

## Review a capture offline

Use `--offline` with either incident selector to review a capture without
credentials or API calls.

```sh
gregale debug investigate --latest --offline
gregale --json debug investigate --incident-dir checkout-incident --offline
```

Offline results report `result.status` as `saved_only`.
`result.saved_evidence` always includes the capture time. It can also
include request timings, 5xx sample counts, or the saved release comparison
for the lead. Release details are limited to the changes stored in the
capture. When only a finding or lead was saved, the output shows that
summary and the capture time.

## Evidence for a failed replacement

When the latest verification found a
[replacement](debug-verify.md#follow-a-replacement-deployment) still
failing, `debug investigate` opens the exact retained request and the release comparison
from that check. Each read has its own status, so an expired request can
appear alongside an available diff. The JSON result includes
`result.verification_evidence[].request` and
`result.verification_evidence[].release_diff`.

```sh
gregale debug investigate --incident-dir checkout-incident --save
```

Use `--save` to attach the request status and timings and the release diff
summary to the exact verification report. Saved summaries include code,
configuration key, and package changes. Review them with `debug investigate
--offline` or `debug handoff`. The handoff includes saved evidence on its
original check, including when reviewing an exported incident archive.

## Collect evidence when verification fails

Use `debug verify --incident-dir DIR --save-on-failure` to collect evidence
as soon as verification finds that an exact replacement still fails. Gregale
saves the verification report first, then gives the evidence reads up to
five seconds in addition to the verification wait budget. The verification's
verdict determines the exit code. JSON output includes `evidence_collection`
with the read statuses and the evidence file when it was saved. Use
`debug status` to see what's available and whether a read can be retried.

## What the evidence shows

For an exact failed replacement, `debug status` and `debug handoff` show
**What the evidence shows**. The summary ties the failed check, retained
request, and recorded release changes to their saved artifacts. It calls
out gaps such as expired requests or unavailable package history, even
when an earlier request summary is still saved.

In JSON, status and the handoff's verification checks expose
`evidence_summary.findings` and any `evidence_summary.gaps`. Each entry's
`source` identifies the artifact by filename and SHA-256 and gives the
JSON Pointer for the supporting field. An empty pointer refers to the
whole artifact. This works offline, including for exported archives.

## Open one evidence source

Copy the `debug evidence` command beside a finding in status or in a
handoff opened from an incident directory or archive. The command
verifies the saved SHA-256, resolves the JSON Pointer, and emits just
the selected value as JSON. Agents can pass the finding's `source`
object directly to `--source`.

```sh
source=$(gregale --json debug status --incident-dir checkout-incident |
  jq -c '.evidence_summary.findings[] | select(.kind == "retained_request") | .source')
gregale debug evidence --incident-dir checkout-incident --source "$source"
gregale debug evidence --archive checkout.incident.json --source "$source"
```

## Open every source behind a check

Use `--summary` to open all saved sources behind the latest readable failed
replacement in one offline run, including when a later check recovered.
Supply either `--incident-dir` or `--archive`.

```sh
gregale debug evidence --archive checkout.incident.json --summary
```

The JSON `results` array includes each source and its verified `value` or
an `error` describing why it could not be opened. If the batch finds no
saved request or diff evidence, it reports that gap as an error for that
item. When a listed artifact is missing, unreadable, or has an archive
hash mismatch, the command keeps other verified results and exits 1.
If there is no readable failed replacement report, there is no summary
to open.

In a handoff from an incident directory or archive, **Open this check**
pins the failed check by its verification SHA-256. Use the timeline's
`open_check_command` in JSON or pass the full SHA-256 explicitly.
The fingerprint must match a readable failed replacement in the selected
incident. The command reports an error if that check is unavailable.

```sh
gregale debug evidence --archive checkout.incident.json \
  --summary --verification-sha256 "$CHECK_SHA"
```

## Retry missing reads

For a failed replacement, `debug status` reads investigation evidence for
the latest verification. It suggests collecting evidence with `--save`
or reopening saved results with `--offline`. A temporary read failure
offers `--retry-missing` when that evidence still needs to be saved. The status
shows the latest outcome and any saved result separately, so an expired
request can still have an earlier saved summary.

Use `--retry-missing` to read and save only evidence that is both missing
and marked retryable. The result shows saved evidence alongside fresh reads,
and the retry stays attached to the same verification. When there are no
eligible reads, the command opens the saved results offline. In
`result.verification_evidence[]`, each result has `source: live` for a new
read attempt or `source: saved` for a reused result. A reused result includes
its original `observed_at` timestamp.

In JSON, read `investigation_evidence.state`, `collected_at`, and the
`request` and `release_diff` results. Each result reports its latest
`status`, any `saved_at` timestamp, and a `retryable` flag when a retry can
fill a gap. Follow `next_action.kind` and `next_action.command` for the
suggested step.

In a handoff from an incident directory, the evidence column offers
**Collect evidence** for an uninvestigated failed replacement or
**Retry missing reads** after a retryable failure. In JSON, the same action
is under `timeline[].next_evidence_action`.

```sh
gregale debug investigate --incident-dir checkout-incident \
  --verification-sha256 "$CHECK_SHA" --save
```

The SHA-256 pins the failed check even after a newer check recovers. Gregale
checks the fingerprint and its association with a saved capture before
reading live evidence, then saves results against that exact report. Use
`--retry-missing` to retry only eligible reads or `--offline` to review the
saved attempts for the pinned check. JSON receipts include
`verification_sha256` when a check is pinned.

## Related

- [Capture an incident with a debug bundle](debug-capture.md)
- [Verify that a fix recovered an incident](debug-verify.md)
- [Write an incident handoff with notes and follow-ups](debug-follow-ups.md)
- [Check an app and explain a rollback](debug-status.md)
