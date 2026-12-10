# Allow or block IP addresses

An `ip` edge rule refuses requests by client IP address before they reach
your app. Use it to keep an admin area to your office, or to shut out one
abusive range. IP rules are on Hobby and above.

## Allow only your office on an admin path

```sh
gregale edge rule create --app my-api --kind ip \
  --match-host @app --match-path '/admin/**' --ip-allow 203.0.113.0/24
```

With `--ip-allow` set, only clients inside those ranges pass. Everyone else
gets 403 `ip_denied`. The same setup is a ready-made recipe, which starts in
log mode so you can check it first:

```sh
gregale edge rule recipe apply allow-ips-only --app my-api --set cidrs=203.0.113.7,198.51.100.0/24
```

Its `path` parameter defaults to `/admin/**`.

To limit the whole app rather than one path, the app's own IP allowlist is
simpler (Pro and Scale):

```sh
gregale app update my-api --public-auth ip_allowlist --ip-allowlist 203.0.113.0/24
```

See [App access control](auth.md#app-access-control). An `ip` rule is the
way to protect only some paths, or to block addresses.

## Block an address or range

```sh
gregale edge rule create --app my-api --kind ip \
  --match-host @app --match-path '/**' --ip-deny 192.0.2.0/24
```

`--ip-deny` is checked after `--ip-allow`, so a denied address inside an
allowed range is still refused. Both flags repeat, and take single addresses
or CIDR ranges, IPv4 or IPv6.

## Block for a limited time

`--expires-in` (or `--expires-at` with an RFC 3339 time) ends the block on
its own:

```sh
gregale edge rule create --app my-api --kind ip --match-host @app --match-path '/**' \
  --ip-deny 192.0.2.0/24 --expires-in 2h --name "block scraper"
```

## Keep the addresses in a list

A list holds IP addresses or ranges once, and any number of rules can use it.
Editing the list updates every rule that names it within seconds. Lists are
on Hobby and above.

```sh
gregale edge rule-list create office-ips --kind ip --item 203.0.113.0/24 --item 2001:db8::1
gregale edge rule-list update office-ips --add 198.51.100.7
```

Use the list in a rule's condition. This rule refuses `/admin` to everyone
outside the list:

```sh
gregale edge rule create --app my-api --kind ip \
  --match-host @app --match-path '/admin/**' --ip-deny 0.0.0.0/0 --ip-deny ::/0 \
  --match '{"not":{"field":"client_ip","op":"in_list","list":"office-ips"}}'
```

A list cannot be deleted while a rule uses it. If a rule's list cannot be
loaded, requests to its hosts get 503 rather than skipping the rule.

## Which address is checked

The client IP is the one the platform's proxy chain vouches for, not an
`X-Forwarded-For` value the client sent. A `headers` rule cannot change it
either. For IPv6, block whole ranges: one machine can hold many addresses.

Responses to requests an `ip` rule covers are marked private for the CDN, so
a response one allowed client saw is never served from the cache to others.

## Related

- [Block or allow countries](edge-geo-blocking.md)
- [Test edge rules safely and roll them back](edge-rule-testing.md)
- [Edge rules](edge-rules.md#ip)
