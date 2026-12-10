# Deploy from any CI with a deploy token

GitHub Actions deploys with OIDC and needs no stored key. Other CI systems,
such as GitLab CI, CircleCI or Jenkins, deploy with a deploy token: a
credential bound to one app that can deploy it and nothing else.

## Create a token

```bash
gregale app deploy-token create --app my-api --label ci   # default expiry: 90 days
```

The token is shown once; store it as `GREGALE_TOKEN` in the CI secret store.
Browser sessions with MFA enabled need verification from the last five minutes
when minting or rotating one.

## Deploy with it

With the token in `GREGALE_TOKEN`, `gregale deploy --name my-api … --wait` reads
the app, deploys it and follows the deployment to the end. The token reaches
no other app, and it cannot read build logs: the wait reports the
deployment's status and failure reason instead. Use a key with `apps:read`
and `gregale logs my-api --deployment <id>` to read the build.

## What a deploy token can do

A deploy token deploys its app and applies the configuration a deploy carries:
app settings, crons, queue bindings, routes, edge rules and inbound webhooks.

It cannot delete or rename the app, add log drains, mirrors or outbound
webhooks, mint consumer keys, AI access tokens or issue ingest tokens, or read
the app's debug requests, crash snapshots or forks; those answer `403` and
need an API key. The OIDC bearer the deploy Action uses has the same limits.

### Edge rules and routes

A deploy token can manage its app's edge rules, but only for that app's own
hosts: a rule's `match_host` must be `@app`, the app's `<slug>.gregale.app`
host or one of its custom domains. The same goes for `routes` and
`async_routes` in a `gregale.yaml` it deploys.

A rule that covers other hosts (`*`, a wildcard, another app's host), or a
route that sends another app's host to this app, needs an account API key,
because edge rules apply to every host they cover across your apps. A route
rule written with a deploy token may serve only the token's app. For the same
reason a deploy token cannot change, delete or roll back over a rule an
account credential wrote for wider hosts, even when the rule is listed under
its app: that answers 403 naming the rule's host, and an account API key makes
the change.

### Manifests with databases, buckets and crons

These credentials deploy a `gregale.yaml` with workflows, companions,
extensions, crons and queue bindings; Gregale checks the plan limits when it
creates the deployment.

- A function-set deploy with crons needs a `deploy:write` key or the OIDC
  credential, since a deploy token reaches only its app's routes.
- Attaching databases or binding buckets grants the app a credential, so a
  manifest with a `databases` block needs `postgres:manage` and one with a
  `buckets` block needs `storage:manage`. The deploy stops before it uploads
  and names the missing scope.

A key created with only `deploy:write` and the deploy Action's OIDC
credential work the same way as a deploy token, for any app in the account.

## Rotate and revoke

```bash
gregale app deploy-token list --app my-api
gregale app deploy-token rotate <token-id> --app my-api   # the old token stops working
gregale app deploy-token delete <token-id> --app my-api
```

Do not store a deploy token where pull request workflows can read it: anyone
who can open a pull request could deploy with it. To read a preview's status
from a pull request run, use the GitHub OIDC exchange instead; see
[Wait for a PR preview in CI](pr-preview-ci.md).

## Related

- [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md)
- [API keys](auth.md#api-keys)
- [Deploys](deploys.md#deploy-tokens)
