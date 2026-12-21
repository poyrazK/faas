# Review and restore stored workflow revisions

Every publish of a stored workflow records an immutable revision. You can list
them, read any one, and restore it as a new draft to publish again.

## What a revision records

A revision holds the definition, the version it was published at, when, the
account and, for key authentication, the API key. Its `definition_hash` is the
SHA-256 of the definition's canonical JSON. Saving drafts and pausing or
resuming automatic starts do not create revisions.

A revision is identified by the version it was published at. Listings show it
as `revision` (and, for compatibility, `version`).

## List and read revisions

```sh
gregale workflow stored revisions list --app billing --name paid-invoice
gregale workflow stored revisions show --app billing --name paid-invoice --revision 42
```

The list is newest first, 50 entries by default; `--limit` (1–100) and
`--offset` page through it. `revisions show` gives the time, the definition
hash, and whether the revision was carried over from earlier publication
history. Definitions stay out of normal output;
`revisions show --definition-out` writes one to a new mode-`0600` JSON file.

Through the API:

```http
GET /v1/apps/billing/workflows/stored/paid-invoice/revisions?limit=50&offset=0
```

and `GET /v1/apps/{slug}/workflows/stored/{name}/revisions/{version}` for one.

## Restore a revision

```sh
gregale workflow stored restore --app billing --name paid-invoice --revision 42 --expected-version VERSION
```

Pass the workflow's current version, or `0` if the workflow was deleted.
Restoring saves the revision as a new draft. It publishes nothing and changes
no runs or accepted events, so validate and publish the draft as usual. A name
the YAML manifest owns still needs explicit takeover at publish time.

Through the API:

```http
POST /v1/apps/billing/workflows/stored/paid-invoice/revisions/42/restore
Idempotency-Key: restore-paid-invoice-42
Content-Type: application/json

{"expected_version": 47}
```

## Revisions from before history existed

When revision history was introduced, Gregale recorded the latest publication
of each existing stored workflow as a `legacy_snapshot`, timed at the
migration. Earlier definitions cannot be recovered.

## Related

- [Write and publish stored workflows with the CLI](stored-workflows-cli.md)
- [Review and restore published revisions](stored-workflow-authoring.md#review-and-restore-published-revisions)
