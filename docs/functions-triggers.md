# Run functions on a schedule, a queue, a bucket or a webhook

In a [functions project](functions-several-in-one-project.md), each function's
triggers live in `gregale.yaml`. After each function deploys, Gregale makes its
triggers match the file.

## Run a function on a schedule

Cron triggers go in the top-level `triggers:` list and name the function:

```yaml
functions:
  - name: digest
    root: functions/digest
triggers:
  - kind: cron
    app: digest                   # a function name
    schedule: "0 8 * * *"
    path: /
```

The function's crons match `triggers:` exactly, so removing one from the file
removes it.

## Run a function on new files in a bucket

```yaml
functions:
  - name: thumbs
    root: functions/thumbs
    bucket_events:
      - bucket: uploads           # bucket name or ID
        events: ["s3:ObjectCreated:*"]
        prefix: images/
```

Notifications from that bucket go to the function. Gregale changes only the
notification rules it created for this function and leaves every other rule
on the bucket alone. Configuring notifications needs the same permissions as
`gregale bucket notifications set`. Use `app:` to manage the bucket through
the app that holds its write grant.

## Give a function a signed endpoint

```yaml
functions:
  - name: payments
    root: functions/payments
    webhooks:
      - name: stripe
        provider: stripe          # stripe, generic, standard_webhooks, github or shopify
        signing_secret_env: STRIPE_WEBHOOK_SECRET
        delivery_path: /
```

The first deploy creates an inbound endpoint from the signing secret in the
named environment variable and prints the endpoint URL once. Register
that URL with the provider. Later deploys update the delivery path. An
endpoint you remove from the file is reported but never deleted, because
deleting it would break the URL the provider calls.

## Push queue messages to a function

```yaml
functions:
  - name: invoices
    root: functions/invoices
    queue_bindings:
      - name: jobs
        queue_name: invoice-jobs
        max_concurrency: 4
```

The fields are those of an app's `queue_bindings:` (`name`, `queue_name`,
`max_concurrency`, `enabled`, `retry_policy`). A function consumes by push,
so `mode` defaults to `push` and `workload_class` to `http`. The function's
bindings match the list by name: one you remove is deleted, and
`queue_bindings: []` removes them all. Without the key, bindings made by hand
are left alone.

## Deliver events to a function

```yaml
functions:
  - name: invoices
    root: functions/invoices
    event_triggers:
      - source: billing.*
        type: invoice.paid
```

The fields are those of a top-level `event_triggers:` entry, except `app:`.
Each deploy adds and updates them, but never removes one.

## Consume realtime messages

A `kind: realtime` trigger runs the function for each message of a realtime
consumer group (see [function triggers](realtime.md#function-triggers)). Once a
function declares one, its realtime triggers match `triggers:` by `slug`, and a
changed endpoint, channel or group replaces the trigger. A function that
declares none keeps realtime triggers created with `gregale trigger create`.

## Deploy without touching triggers

`gregale deploy --no-triggers` deploys code without changing crons, bucket
events or webhooks.

## Related

- [Declare a function's settings in its handler file](functions-config-in-code.md)
- [Several functions in one project](functions.md#several-functions-in-one-project)
