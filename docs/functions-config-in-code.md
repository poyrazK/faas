# Declare a function's settings in its handler file

A Node or Python handler can declare its own settings, so a new function is
one file. `gregale deploy` reads the config without running your code.

## Export a config

```js
// functions/digest/handler.js
export const config = { cron: "0 8 * * *", ramMb: 512 };

export default {
  async fetch(request) {
    return Response.json({ sent: true });
  },
};
```

```python
# functions/thumbs/handler.py
config = {"queue": "thumbs", "request_timeout_s": 60}

def handler(event, ctx):
    return {"status": 200, "body": {"ok": True}}
```

With the SDK installed you can use the typed helpers instead:
`export const config = defineConfig({...})` from `@gregale/sdk-node`, or
`@function(cron="0 8 * * *")` from `gregale` on `handler`.

## Generate the files

`gregale add function NAME --trigger http|cron|queue|bucket|webhook` writes a
directory with a handler that declares its config, a test beside it and, for
Node, a `package.json`; `--lang python` picks Python. Nothing is created
remotely until you deploy:

```bash
gregale add function digest --trigger cron --schedule "0 8 * * *"
node --test functions/digest/handler.test.js
gregale deploy
```

## Which keys you can set

The keys are the fields of a `functions:` entry in `gregale.yaml`, in
snake_case or camelCase, plus two shorthands:

- `cron`: a schedule or a list of them; the function is called on path `/`.
- `queue`: a queue name or a list; its messages are pushed to the function.

`name`, `root` and `handler` come from where the file is.

Values must be literals: strings, numbers, booleans, null, lists and objects.
A variable or `process.env.X` is an error naming the file and line. Put values
that change between deploys in `env` or secrets.

## How functions are found

With no `functions:` key in `gregale.yaml`, or no `gregale.yaml` at all, every
`functions/<name>/` directory whose `handler.js`, `handler.mjs` or `handler.py`
declares a config deploys as function `<name>`. Directories without a config
are left alone.

A function deployed on its own with `gregale deploy --function` does not use
the config in its handler file. The deploy warns and lists the settings it
left out.

## When gregale.yaml also sets a value

For a function listed in `functions:`, each field the entry sets is kept and
the code fills in only the rest. A cron trigger for the function in
`triggers:` replaces the code's `cron`.

`gregale deploy --plan` and every deploy list the settings that came from
code.

## Related

- [Add system packages to a function](functions-image-in-code.md)
- [Deploy several functions from one project](functions-several-in-one-project.md)
- [Run functions on a schedule, a queue, a bucket or a webhook](functions-triggers.md)
- [Config in code](functions.md#config-in-code)
