# Fix WAF false positives

A WAF rule sometimes flags legitimate requests: a docs search that contains
SQL, a CMS editor that posts HTML, a GraphQL query. Find them in the review,
then exclude the CRS rule that fires, on the paths where it fires.

## Find the false positives

```sh
gregale edge rule waf review --app my-api
gregale edge rule waf review --app my-api --rule <rule-id> --since 24h
```

The review groups detections by WAF rule, CRS rule and path, with IDs in
paths grouped together (`/orders/{id}`). Each group is marked:

| Assessment | Means |
|---|---|
| `likely_false_positive` | A known false positive (below), sent the way real users send it: by at least 3 clients on 3 networks over at least 2 hours, with none sending most of it |
| `likely_attack` | Clients flagged across many paths, as scanners are |
| `review` | Read the example requests before you decide; the reason says what is missing |
| `excluded` | Already excluded |

A few addresses probing one endpoint can look like a false positive, so open
a `review` group's example request before excluding anything:

```sh
gregale edge rule events --app my-api --request-id <request-id>
```

## Exclude a CRS rule

```sh
gregale edge rule waf update <rule-id> --add 942100
gregale edge rule waf update <rule-id> --remove 942100
```

This keeps the rest of the WAF rule. In the dashboard, the Edge rules page
shows the same review with an Exclude button on `likely_false_positive`
groups.

An exclusion applies to every path the WAF rule covers. To keep a CRS rule on
most paths, split the WAF rule: one on the affected path with the exclusion,
and one with a `--match-path` that leaves it out.

## Known false positives

These score as attacks at paranoia level 1:

| Traffic | CRS rule IDs |
|---|---|
| A GraphQL query in the URL with a field named like a SQL function (`user(id: 5)`) | 942190 |
| GraphQL request bodies | 932235, 942290; 942190 for a field such as `user(id: 5)` |
| Prose with SQL keywords after a semicolon (`...; select one from the list`) | 942350 |
| Content that is SQL, HTML or code: a docs search, a CMS editor, a snippet tool | 942100, 941160 |
| Text with shell commands: a README, a code snippet (`npm install && npm run build`) | 932125, 932230, 932235, 932250, 932260 |
| Methods other than GET, HEAD, POST, OPTIONS, PUT, PATCH and DELETE, such as WebDAV's `PROPFIND` | 911100 |

Excluding the shell command rules turns off most command-injection detection,
so do it only on the paths that take such text. The review marks these groups
`review`, never `likely_false_positive`: a README and a command injection trip
the same rules. Which of the five fire depends on the commands shown, and
less common commands can trip other 932 rules.

On `/graphql`, `/api/graphql` and paths you list with
`--waf-graphql-paths`, the WAF can score a query by its string values instead
of its text, so field names and braces no longer look like SQL. This reaches
accounts one by one; until it reaches yours, exclude 942190, 932235 and
942290 on GraphQL routes.

## Long URLs and large headers

In warn and block, a URL over 8 KiB, a header value over 4 KiB or more than
16 KiB of headers counts as a detection (`uninspected-uri` or
`uninspected-headers`) without being checked. If your app legitimately
receives them, keep the WAF rule in observe on those paths, or send the data
in a body.

## Gregale emergency rules

When an exploit for widely used software is published, Gregale can add an
emergency rule (`GM-0001`, `GM-0002`, ...) that checks every app, on every
plan, whether or not the app has its own WAF rule. Its matches appear in the
review and events as "Gregale emergency rule GM-NNNN".

```sh
gregale edge rule emergency list --app my-api --window 7d
gregale edge rule waf review --app my-api --rule GM-0001
```

If one refuses requests your app needs, turn it off for that app. The change
reaches every gateway within seconds:

```sh
gregale edge rule emergency disable GM-0001 --app my-api
gregale edge rule emergency enable GM-0001 --app my-api
```

A turned-off rule no longer protects the app, so patch the affected software.

## Related

- [Add a web application firewall to your app](waf.md)
- [Security](security.md#web-application-firewall)
