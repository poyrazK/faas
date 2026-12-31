# Route issues to owners and share triage views

[Gregale Issues](issues.md) can assign each new issue to a person or team as
soon as it opens, import those rules from a `CODEOWNERS` file, and save the
inbox filters your team uses every day.

## Assign new issues automatically

Write the rules as an ordered list. Every field you fill in on a rule must
match, and the first matching rule assigns the issue:

```json
{
  "rules": [
    {"source_path_prefix": "/app/src/payments", "tag": "component=payments", "assignee_team_id": "TEAM_UUID"},
    {"source_kind": "worker", "assignee_account_id": "ACCOUNT_UUID"},
    {"route_prefix": "/exports", "assignee_account_id": "ACCOUNT_UUID"}
  ]
}
```

```sh
gregale debug issue ownership-rule set --app exports --rules-file issue-routing.json
gregale debug issue ownership-rule get --app exports
```

A rule can match on:

| Field | Matches |
|---|---|
| `exception_type` | the exact exception type |
| `source_kind` | `exception`, `http`, `runtime`, `worker` or `browser` |
| `route_prefix` | a route and the paths under it: `/exports` matches `/exports/42`, not `/export-service` |
| `source_path_prefix` | any application frame under a source directory, using mapped paths when [source maps](issues-source-maps.md) are on |
| `tag` | an exact reported tag, such as `component=payments` |

Assign to one person (`assignee_account_id`, the app owner or an active
organization member) or one team (`assignee_team_id`). An app can have up to 50
rules. `set` replaces the whole policy, and an empty `rules` list turns routing
off.

Rules apply only to newly created issues. Existing issues keep their owners, and
a later occurrence never overrides an assignment someone made by hand. Each
automatic assignment shows in the issue's activity and sends `issue.assigned`
to subscribed webhooks.

## Create teams

A team has members and a shared inbox inside one app. Members must already be
the app owner or organization members; joining a team grants no extra access.

```sh
gregale debug issue teams save --app exports --key payments --name Payments --members ACCOUNT_UUID,ACCOUNT_UUID
gregale debug issue teams get --app exports --key payments
gregale debug issue teams inbox --app exports --key payments
gregale debug issue assign ISSUE_ID --app exports --team TEAM_UUID
```

`teams save` prints the team's UUID, which ownership rules and assignments use.
Saving an existing key updates the team and keeps its UUID. An app can have up
to 20 teams of 1 to 50 members.

## Import rules from CODEOWNERS

Map each owner in your `CODEOWNERS` file to an account or a team:

```json
{
  "@alice": "ACCOUNT_UUID",
  "@org/payments": {"team_id": "TEAM_UUID"}
}
```

Preview the rules it produces, offline, then apply them:

```sh
gregale debug issue codeowners preview --file CODEOWNERS --bindings-file owners.json --source-root /app
gregale debug issue codeowners apply --app exports --file CODEOWNERS --bindings-file owners.json --source-root /app --replace
```

For this `CODEOWNERS` file:

```text
* @alice
/src/payments/ @org/payments
```

the preview prints the routing policy with the line each rule came from:

```json
{
  "rules": [
    {"source_path_prefix": "/app/src/payments", "assignee_team_id": "TEAM_UUID"},
    {"source_path_prefix": "/app", "assignee_account_id": "ACCOUNT_UUID"}
  ],
  "rule_lines": [2, 1]
}
```

`--source-root` is the directory your code runs from, so `/src/payments/`
becomes `/app/src/payments`. As in GitHub, the last matching line wins; on a
line with several owners, the first one becomes the assignee. Apply replaces
the whole ownership policy and leaves existing issues alone.

The importer supports root defaults (`*`, `/`, `/**`) and literal paths such as
`/src/payments/`. It rejects other globs, bare file names and lines without an
owner instead of skipping them. Limits: 256 KiB, 4,096 lines, 256 bindings and
50 rules.

## Save views your team shares

Save a filtered inbox under a name everyone on the app can open:

```sh
gregale debug issue views save --app exports --key payments-open --name "Payments open" --state open --team TEAM_UUID
gregale debug issue views save --app exports --key my-impact --name "Mine by impact" --state open --assignee me --sort impact
gregale debug issue views list --app exports
gregale debug issue views apply --app exports --key payments-open
gregale debug issue views delete --app exports --key my-impact
```

A view stores filters, not results, so it always shows current issues. `me`
means whoever opens the view. Views filter by state, environment, assignee or
team, ordering, minimum verified customers and one tag. In the dashboard, filter
the inbox and choose **Save or replace current filters**. An app can have up to
20 views.

## Triage several issues at once

Select issues in the dashboard, or name them in the CLI:

```sh
gregale debug issue update --app exports --issues ISSUE_ID_1,ISSUE_ID_2 --action resolve --deployment FIXED_DEPLOYMENT_ID
gregale debug issue update --app exports --issues ISSUE_ID_1,ISSUE_ID_2 --action assign --team TEAM_UUID
gregale debug issue update --app exports --issues ISSUE_ID_1 --action ignore --until 2027-01-15T00:00:00Z
```

The action applies to 1 to 50 issues together, or to none if one of them fails.
Here `--until` takes a timestamp; the single-issue `ignore` command also accepts
a duration such as `7d`.

## Related

- [Gregale Issues](issues.md): triage and regressions.
- [Get alerted on new issues and spikes](issues-alerts.md).
- [Control how errors group](issues-grouping.md).
- [Issues reference](issues-reference.md#teams-and-codeowners): every option.
