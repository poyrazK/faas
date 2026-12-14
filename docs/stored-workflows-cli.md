# Write and publish stored workflows with the CLI

The CLI takes a stored workflow definition as YAML or JSON. Validate it, save it
as a draft, and publish the draft, passing the version each write returns to
the next one.

## Save and publish a draft

```sh
gregale workflow stored validate --app billing --file paid-invoice.yaml
gregale workflow stored apply --app billing --file paid-invoice.yaml --expected-version 0
gregale workflow stored publish --app billing --name paid-invoice --expected-version VERSION
```

Validation reports errors without running or saving anything. Use
`--expected-version 0` only for a new draft. `VERSION` is the `version` the
previous write returned, also shown by `get` and `list`.

Versions come from one counter shared by every stored workflow in the app and
are never reused, so a new draft usually gets a version above 1. Publish with
the version `apply` returned, not `1`. A version conflict means someone else
changed the draft; read it again before retrying.

If the app's YAML manifest owns the name, pass `--take-over-manifest` to
`publish` only when this workflow should take ownership of it.

## See what is there

```sh
gregale workflow stored list --app billing
gregale workflow stored get --app billing --name paid-invoice
gregale workflow stored health --app billing --name paid-invoice
```

`list` and `get` show the current version, the published version, ownership
and whether automatic starts are on, without the definition. To export the
definition, write it to a new file:

```sh
gregale workflow stored get --app billing --name paid-invoice --definition-out paid-invoice.json
gregale workflow stored get --app billing --name paid-invoice --definition-out published.json --published
```

The first exports the draft and the second the published definition. Files are
written with mode `0600`, and an existing path is never overwritten.

## Pause and resume automatic starts

```sh
gregale workflow stored pause --app billing --name paid-invoice --expected-version VERSION
gregale workflow stored resume --app billing --name paid-invoice --expected-version VERSION
```

Pausing stops future scheduled and event starts. Runs already going and events
already accepted continue, and republishing keeps the pause. After a resume,
schedules skip the minutes they missed and start again at the next evaluation.
Manual runs still work while paused and use the published definition with real
side effects.

Both commands advance the workflow's version but publish nothing and add no
revision.

## Delete a stored workflow

```sh
gregale workflow stored delete --app billing --name paid-invoice --expected-version VERSION --yes
```

If the workflow took over a name from the YAML manifest, add
`--restore-manifest` to hand the name back to the manifest's definition:

```sh
gregale workflow stored delete --app billing --name paid-invoice --expected-version 48 --yes --restore-manifest
```

## Related

- [Review and restore stored workflow revisions](stored-workflows-revisions.md)
- [Start a stored workflow from a template](stored-workflows-templates.md)
- [Author stored workflows with the CLI](stored-workflow-authoring.md#author-stored-workflows-with-the-cli)
