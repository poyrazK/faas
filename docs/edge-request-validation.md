# Validate request bodies with JSON Schema at the edge

A `validate` edge rule checks requests against JSON Schema before they reach
your app. Malformed requests get 422 at the edge, and a `limit` rule refuses
bodies that are too large. Both are on every plan.

## Check a JSON body

Save the schema to a file:

```json
{"type": "object", "required": ["email"],
 "properties": {"email": {"type": "string", "format": "email"}}}
```

Then create the rule:

```sh
gregale edge rule create --app my-api --kind validate \
  --match-host @app --match-path /users --match-method POST \
  --validate-schema @user.schema.json --validate-content-type application/json
```

Schemas use JSON Schema Draft 2020-12, at most 64 KiB, with no external
`$ref`. A request whose `Content-Type` is not in the list gets 415.

## Choose what a failure does

| `--validate-mode` | A failing request |
|---|---|
| `block` (default) | gets 422 `request_validation_failed`, with each error listed in `errors` |
| `observe` | passes, and is counted |
| `warn` | passes, with `X-Validation-Warning: <rule id>` on the response |

Start new rules in `observe`, check the validation failures with
`gregale edge rule summary --app my-api --range 24h`, then switch to `block`.

## Check path, query and header values

Path, query and header values are converted to the declared types before
they are checked. For a path parameter, give the template and write the
placeholder as `?*` in `--match-path`:

```sh
gregale edge rule create --app my-api --kind validate \
  --match-host @app --match-path '/users/?*' --match-method PUT \
  --validate-path-template '/users/{id}' \
  --validate-path-schema '{"type":"object","properties":{"id":{"type":"integer"}}}'
```

`--validate-query-schema` and `--validate-headers-schema` work the same way.
A rule needs a body schema, parameter schemas or both.

## Reject fields the schema does not declare

`--validate-reject-unknown-fields` refuses properties the schema does not
list. A body that names one property twice in an object, or in two spellings
that differ only in case (`role` and `ROLE`), always fails: some frameworks
read property names without regard to case, so the second spelling would
reach your app unchecked.

## Cap the request body size

```sh
gregale edge rule create --app my-api --kind limit \
  --match-host @app --match-path /upload --limit-max-body-bytes 5242880
```

A body over the cap (1 byte to 25 MiB) gets 413 `request_too_large`. A
request whose `Content-Length` is already over the cap is refused before any
of the body is read. On an app with streaming turned on, the cap that applies
is `--limit-max-body-bytes-streaming` (up to 100 MiB).

A `validate` rule reads the body into memory to check it, up to
`--validate-max-body-bytes`, or 25 MiB if that is unset, or your plan's
request body cap if that is lower.

## Related

- [Rate limit an API without changing code](edge-rate-limits.md)
- [Add a web application firewall to your app](waf.md)
- [Edge rules](edge-rules.md#validate)
