# Gregale preview browser check

Generate a workflow for a single-app protected HTTP preview in app mode.

```sh
gregale github setup shop-api --repo OWNER/REPO \
  --verify-preview /healthz --browser-checks tests/preview.spec.ts
```

Add the spec, a root `package.json`, and a locked `@playwright/test` dependency
to the repository. The workflow installs Chromium and runs the spec at the
deployed commit. Use relative URLs with Playwright's `page` or `request`
fixture. The action supplies its own Chromium configuration, base URL,
and host-only browser session for the deployment. The initial browser request
uses the granted verification path to confirm the response's deployment ID.
Gregale can also select an explicitly declared GET route for a workload
without a response check. Grants without a probe path use `/`.

```ts
import { expect, test } from '@playwright/test';

test('FastAPI documents the health endpoint', async ({ page, request }) => {
  await page.goto('/docs');
  await expect(page.locator('.swagger-ui')).toBeVisible();
  const response = await request.get('/openapi.json');
  expect(response.ok()).toBe(true);
  expect((await response.json()).paths).toHaveProperty('/healthz');
});
```

The workflow listens to the GitHub App's successful `deployment_status`
events and requires its Deployments permission. It exchanges GitHub OIDC for
a browser session valid for at most 20 minutes, scoped to GET and HEAD on the
exact deployment. A completed check ends its session. The action reports the
outcome, first failing test title or setup step, and GitHub run. Failures appear
on the browser job and in the Gregale preview check summary. Preview readiness
and HTTP verification keep their own results. Re-run the GitHub job to retry
the same deployment.

For a staged production release, use `--verify-production /healthz` with
`--require-browser-check tests/production.spec.ts`. The action uses the
same test setup against the zero-traffic production candidate. Promotion
requires a passing browser check for that deployment.

## Require a check across a project preview

Run `gregale github setup web --preview --require-preview-browser-check tests/preview.spec.ts`
on the root app. Commit the generated workflow and repository Playwright spec.
The generated job allows 35 minutes. It installs repository dependencies and
Chromium before requesting browser sessions, leaving the access window for the
workload probes and Playwright spec. Rerun the setup command and commit the
generated update to apply this schedule to an existing workflow.

Each selected protected HTTP workload gets a deployment-bound browser session.
The spec uses the root preview as its base URL and can read the exact origins
of other workloads from the `GREGALE_PREVIEW_WORKLOAD_URLS` JSON map, keyed by
parent app slug.

The PR's `gregale-preview` check waits for the browser result. It records the
first failure, run link, and workload deployment IDs. A new deployment of any
selected workload requires a fresh run.
