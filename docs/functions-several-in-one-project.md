# Deploy several functions from one project

List your functions in `gregale.yaml` and one `gregale deploy` deploys each
as its own function app, named `<project>-<name>`.

## List the functions

Give each function its own directory with `root:`. Gregale looks there for a
conventional `handler.js`, `handler.py` or Go `main`:

```yaml
functions:
  - name: thumbs
    root: functions/thumbs        # handler.js, handler.py, or a Go main
    runtime: node24               # optional; inferred from the handler file
  - name: payments
    root: functions/payments
  - name: digest
    root: functions/digest
```

```bash
cd shop
gregale deploy            # deploys shop-thumbs, shop-payments, shop-digest
gregale deploy --dry-run  # previews each function without changing anything
```

The project part of each name is the name a plain deploy would use: `--name`,
or the directory's name.

## Share code between functions

Node and Python functions can live side by side in one source tree and import
shared code as usual. Name each function's file with `handler:`; `root:` then
defaults to the project directory:

```yaml
functions:
  - name: resize
    handler: api/resize.js        # imports ../lib/images.js
  - name: invoices
    handler: api/invoices.py      # imports helpers from api/
    runtime: python313            # optional; .js → node22, .py → python312
```

Each function uploads and builds the shared tree and loads its handler file
where it lives, so relative imports keep working. A Node handler is a `.js` or
`.mjs` file and a Python handler a `.py` file, with the same exports as a
single function. Inside a monorepo workspace, each function's build includes
the workspace, so functions can share packages too.

Go functions are each built from their own `main`, so give every Go function
its own `root:`. Two functions may share a root only when their handlers
differ.

## When a deploy fails part way

Functions deploy in the order listed. If one fails, the rest are not
attempted and the summary says which functions are live. Fix it and run
`gregale deploy` again.

## Deploy code only

`gregale deploy --no-triggers` deploys the code without changing crons, bucket
events or webhooks.

## Remove a function

A function you delete from the list keeps its app. The deploy names it, and
`gregale app delete <slug> --yes` deletes it.

## What else the file can hold

A manifest with `functions:` holds only `functions`, cron `triggers` and
`schema_version`. Other sections configure a single app, so set them on each
function's app after deploying.

## Related

- [Declare a function's settings in its handler file](functions-config-in-code.md)
- [Set RAM, timeouts, env and secrets for each function](functions-per-function-settings.md)
- [Run functions on a schedule, a queue, a bucket or a webhook](functions-triggers.md)
- [Several functions in one project](functions.md#several-functions-in-one-project)
