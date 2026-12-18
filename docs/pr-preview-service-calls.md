# Reach other services from a PR preview

A pull request that changes one service often needs the services it calls.
Gregale previews the bound service together with its dependencies, keeps
calls between them inside the same pull request, and refuses calls to
production services unless you opt in.

## Which services a preview includes

On each PR head update, Gregale scans the source and provisions the bound
workload's transitive `depends_on` app closure, in dependency order:

- Under the `project` service policy, every other callable workload of the
  project joins the preview, since the preview may call any of them without
  declaring it. Workers, jobs and scheduled workloads join only as declared
  dependencies.
- Under other policies, unrelated project workloads are not copied.

Retries reuse the same preview rows; closing the PR closes the sibling rows
together. Managed services are external to this fan-out.

A newly declared dependency with no production app gets a preview-only
sibling from the PR source, with no environment or credentials copied from the
bound workload. If a production app for that workload appears later,
subsequent pushes reuse that sibling. An existing non-deleted but inactive
production dependency is still rejected.

Enqueue order does not guarantee that a dependency is live before its caller
starts, so applications should tolerate a briefly unavailable dependency
during boot.

## Which preview a request reaches

A project PR preview first resolves a service name inside its own account,
project, and PR. If that workload preview exists, the call stays isolated; a
preview in another PR, project, or account is never eligible.

Apps bound to a repository without a project are previewed together, one
preview set per pull request. A preview in such a set calls the other apps of
the set by their production names and reaches their previews of the same pull
request. It never reaches a production app: a call to an app the set does not
preview answers `403 preview_production_dependency_denied`, and a preview of
another pull request is refused. To let previews call a production
dependency, put the apps in a project and use its `preview_service_policy`.

## Frontend build URLs

A frontend's public build URLs (`VITE_…_URL`, `NEXT_PUBLIC_…_URL` and the other
frontend prefixes) follow the pull request too. When a URL names the Gregale
host of an app the pull request previews, its preview is built with that app's
preview host instead, so the preview's browser calls reach the PR's own
backend. URLs on other hosts, including custom domains, are built as they are.

## Calls to production services

When a dependency preview is absent, the gateway considers the **production**
service, and its side effects are real if policy permits it. Gregale denies
that boundary by default. The proxy returns `403 application/problem+json`
with code `preview_production_dependency_denied` before endpoint discovery or
wake-up, so the rejected call cannot consume production capacity or reach
customer code.

A customer who intentionally uses preview-safe production dependencies can
opt in:

```bash
gregale github setup checkout --preview-service-policy allow_marked
```

Use `--preview-service-policy allow_marked` only when the production
dependency is intentionally preview-safe. Projects that were backfilled to
`allow_marked` before the default changed were reset to `deny` and must opt in
again.

## Tell preview calls apart

Gregale marks every call made by a preview, including isolated sibling calls,
with `X-Faas-Caller-Env: preview` and
`X-Faas-Caller-Preview-Of: <production app slug>`. Both are platform-owned and
cannot be set by a workload. See [networking](networking.md) for how to use
them to skip side effects or refuse the call, and for the separate
preview-to-preview and preview-to-production counters.

## Databases and other datastores

Direct preview bucket creation and manual PostgreSQL bindings return
`409 pr_preview_resource_unsupported`. For an external datastore, give
previews test credentials in the production app's `pr-preview` scope. See
[Environment variables and secrets in PR previews](pr-preview-environment-variables.md).

## Related

- [Choose which pull requests get previews](pr-preview-settings.md)
- [Networking](networking.md)
- [PR preview environments](preview-environments.md#internal-service-calls-from-a-preview)
