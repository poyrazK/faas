# Block or allow countries

A `geo` edge rule refuses requests by the client's country before they reach
your app. Geo rules are on every plan.

## Block countries

```sh
gregale edge rule create --app my-api --kind geo \
  --match-host @app --match-path '/**' --geo-deny KP --geo-deny IR
```

Countries are ISO 3166-1 alpha-2 codes. A refused request gets 403
`geo_denied`.

The `block-countries` recipe sets up the same block and starts in log mode,
so you can see who it would refuse first:

```sh
gregale edge rule recipe apply block-countries --app my-api --set countries=KP,IR
```

## Allow only some countries

```sh
gregale edge rule create --app my-api --kind geo \
  --match-host @app --match-path '/**' --geo-allow DE --geo-allow FR --geo-allow NL
```

With `--geo-allow` set, only clients in those countries pass. `--geo-deny` is
checked after `--geo-allow`, as for IP rules.

## Addresses with no country

The country database places some addresses in no country, such as reserved
ranges and ones allocated after the database was built:

- A rule with only `--geo-deny` lets them through.
- A rule with `--geo-allow` refuses them with 403 `geo_denied`.

If the database cannot be read, a matched geo rule answers 503 rather than
skipping the check.

## Where the country comes from

Countries come from the DB-IP country database the platform installs and
updates monthly. Headers the client or a CDN sends are not used, so a client
cannot claim another country.

## Combine countries with other conditions

`country` also works as a condition on other rules. This throttle applies only
to clients outside the US and Canada:

```sh
gregale edge rule create --app my-api --kind throttle \
  --match-host @app --match-path '/search/**' \
  --throttle-requests-per-second 2 --throttle-burst 5 --throttle-key-by ip \
  --match '{"field":"country","op":"not_in","values":["US","CA"]}'
```

## Limits

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `geo` rules per app | 1 | 5 | 25 | 100 |

## Related

- [Allow or block IP addresses](edge-ip-rules.md)
- [Test edge rules safely and roll them back](edge-rule-testing.md)
- [Edge rules](edge-rules.md#geo)
