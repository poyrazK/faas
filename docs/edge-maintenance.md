# Show a maintenance response for part of an app

A `maintenance` edge rule answers matching requests with 503 and a message,
so you can take one area offline while the rest of the app keeps serving.
To take the whole app offline, use the app's maintenance mode. Both are on
every plan.

## Take one area offline

```sh
gregale edge rule create --app my-api --kind maintenance \
  --match-host @app --match-path '/billing/**' \
  --maintenance-retry-after-seconds 600 \
  --maintenance-message "Billing is down for an upgrade until 14:00 UTC."
```

Matched requests get 503 `edge_rule_maintenance` in the
[problem format](errors.md), with your message as the detail and a
`Retry-After` header. Without `--maintenance-retry-after-seconds`, clients are
told to retry after 60 seconds; the most is 86400. The message is at most
512 bytes.

## End it on a schedule

Give the rule an end time, and it stops applying on its own:

```sh
gregale edge rule create --app my-api --kind maintenance \
  --match-host @app --match-path '/billing/**' \
  --maintenance-message "Billing is down for an upgrade." --expires-in 2h
```

Otherwise switch it off with `gregale edge rule update <rule-id> --disable`,
or delete it.

## Keep access for your team

Add a condition, and requests from your own addresses still reach the app
while everyone else sees the maintenance answer:

```sh
gregale edge rule create --app my-api --kind maintenance \
  --match-host @app --match-path '/billing/**' \
  --maintenance-message "Billing is down for an upgrade." \
  --match '{"not":{"field":"client_ip","op":"in_list","list":"office-ips"}}'
```

See [Allow or block IP addresses](edge-ip-rules.md#keep-the-addresses-in-a-list)
to create the list.

## Take the whole app offline

```sh
gregale app update my-api --maintenance
gregale app update my-api --no-maintenance
```

In maintenance mode every request gets 503, and deliveries such as queue
messages wait until you switch it off.

## Uptime monitors

Maintenance answers come before the app's health-check answer, so an uptime
monitor sees 503 while maintenance is on. Pause the monitor, or leave the
health path out of the rule's `--match-path`.

## Related

- [Test edge rules safely and roll them back](edge-rule-testing.md)
- [Edge rules](edge-rules.md#maintenance)
