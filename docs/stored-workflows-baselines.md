# Promote, use and retire named baselines

A named baseline such as `production` or `staging` points at the live
verification suite that a release track compares against. CI gates by name
instead of copying suite IDs. A baseline name is metadata: it doesn't select
an environment, change routing, start workflows or check assertions.

Promoting and retiring need a token with deploy-write scope. Listing,
reading history and gating need app-read scope. All of these work while
workflow execution is turned off.

## List baselines

```sh
gregale workflow stored baseline list --app billing --name paid-invoice --json
```

This returns up to 20 baselines sorted by name, with each one's current
evidence health. In the dashboard, the **Named baselines** catalog shows each
baseline's current suite, policy and target, retained case results, what
blocks renewal, and links to inspect them. **Prepare replacement suite** takes
you to the saved-suite controls; starting real work and promoting still need
their own confirmations.

Evidence availability and renewal readiness are separate. A baseline's
passing reports can stay usable even when its target is old or its runs are
older than the policy's age limit for a new promotion. The catalog checks
renewal against the original run times; it doesn't refresh evidence or give a
CI verdict.

## Promote a suite in the dashboard

Select a retained live suite and open **Named baselines**. Enter a baseline
name to see its current receipt, policy and promotion history. Review the
version 2 policy and choose **Preview promotion** to see whether the suite
qualifies, what blocks it, missing required cases and the age of its runs.
The preview only reads recorded evidence. A new name suggests all selected
cases and a one-hour age limit; adjust these to your release process.

A passing preview offers a separate confirmation that shows the exact suite,
target and expected baseline revision. Confirming runs the same checks as the
CLI. If the result is uncertain, submit the same form again to keep its
promotion ID. A conflict means someone else promoted first: review the
current baseline and preview again. The panel also gives a CI command for the
selected candidate; choose a different suite from the baseline before you use
it.

## Promote a suite from the CLI

Run and check the suite first, then promote it with a
[version 2 gate policy](stored-workflows-ci-gate.md#limit-evidence-age). Use a
new UUID for each promotion and keep it for retries:

```sh
gregale workflow stored baseline promote --app billing --name paid-invoice \
  --baseline-name production --suite 00000000-0000-4000-8000-000000000010 \
  --promotion-id 00000000-0000-4000-8000-000000000020 --expected-revision 0 \
  --expected-version 7 --expected-published-version 4 \
  --expected-deployment-id 00000000-0000-4000-8000-000000000002 \
  --policy stored-workflow-gate-policy.json --json

gregale workflow stored baseline get --app billing --name paid-invoice \
  --baseline-name production --json
gregale workflow stored baseline history --app billing --name paid-invoice \
  --baseline-name production --json
```

`--expected-revision 0` creates a new name. For later promotions, read the
current receipt and pass its revision; a stale revision returns a conflict
(409, CLI exit 5). Promotion checks the exact target, every selected case,
required coverage and run age again from retained evidence, so a failed,
unchecked, incompatible, incomplete or outdated suite can't be promoted.

Each receipt records the promotion ID, revision, previous receipt,
authenticated account and API key, time, suite target, policy and hash,
passed count and oldest run age, with no run inputs, outputs or assertion
values. Retry an uncertain promotion only with its original promotion ID,
expected revision, suite, target, policy and credentials. An identical retry
returns the original receipt, even after a later promotion, without moving
the baseline back or renewing evidence.

## Gate CI by name

```sh
gregale --non-interactive workflow stored live gate --app billing --name paid-invoice \
  --baseline-name production --candidate 00000000-0000-4000-8000-000000000011 \
  --expected-version 7 --expected-published-version 4 \
  --expected-deployment-id 00000000-0000-4000-8000-000000000002 --json
```

Use either `--baseline` or `--baseline-name`, not both. A named gate uses the
version 2 policy saved with the receipt. If you also pass `--policy`, its hash
must match, or the gate is inconclusive (7) with `baseline_policy_mismatch`;
promote a policy change before gating by name.

The named gate makes two reads within one ten-second budget: it resolves the
receipt, then compares against its exact suite. Reports add `baseline_name`
and `resolved_baseline`. If someone promotes between the two reads, the
report still names the revision it resolved. The candidate must be a
different suite from the baseline, or the gate exits 1. A missing baseline or
suite exits 4, with no fallback to another suite.

## Limits and retention

| Limit | Value |
| --- | --- |
| Active baseline names per stored workflow | 20 |
| Names ever used per stored workflow | 100 |
| Receipts kept per name | 100, newest first |
| Name | 1–63 lowercase letters, digits or hyphens, starting and ending with a letter or digit |
| Promotion request / stored receipt | 20 KiB / 32 KiB |
| Policy | 16 KiB |

Reuse a release-track name instead of creating one per build. The current
baseline's suite is protected from normal suite pruning, but its runs and
reports still expire, normally 30 days after the run completes, whatever the
policy says. Renew the baseline before that. Missing evidence blocks gates;
receipts can't recreate it. Clearing saved cases keeps receipts but removes
evidence, and deleting the stored workflow removes its baseline history.

## Retire a baseline

Use **Retire this baseline** in the dashboard, review the name and revision,
and confirm. From the CLI, pass a stable UUID:

```bash
gregale workflow stored baseline retire --app billing --name paid-invoice \
  --baseline-name production --retirement-id 00000000-0000-4000-8000-000000000012 \
  --expected-revision 3 --confirm-retirement --json
```

Retiring reserves the name permanently, frees one of the 20 active slots and
releases its suite's retention pin. Evidence isn't deleted right away, since
other baselines or recovery windows can still pin the same suite.

After retirement, looking up the name returns HTTP 410, and named gates exit 4
with `baseline_retired`, so CI must choose another active baseline. A gate
that resolved the receipt before retirement keeps its result. Listings leave
retired names out; `baseline history` with the retired name shows its
promotion receipts and the retirement receipt. Retry an uncertain retirement
with the original UUID and expected revision.

## Related

- [Gate CI on stored workflow suite evidence](stored-workflows-ci-gate.md)
- [Run and compare live verification suites](stored-workflows-live-suites.md)
- [Verify a deployed stored workflow from CI](stored-workflows-verify-from-ci.md)
- [Test stored workflows](stored-workflow-testing.md)
