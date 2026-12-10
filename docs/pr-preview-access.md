# Protect and share a PR preview

A pull-request preview is protected the same way its production app is. To let
a reviewer see it, share a short-lived browser link or one verified route
instead of opening the gates.

## Previews keep production's gates

Previews keep their production app's access and egress gates:

- password and API key (`require_authn` and bearer public auth);
- IP allowlist, signed-request, consumer-auth and platform-tenant
  requirements;
- the egress allowlist and the security posture policy for deploys;
- the app's visibility;
- its declared-route contract: when production answers only the routes its
  imported OpenAPI document declares, so do its previews, held to the
  production app's document.

A gate changed on the production app applies to its live previews at once.
Previews also apply the production app's `@app` edge rules (`jwt`, `ip`,
`geo`, `waf`, `challenge` and the other kinds, except `route` and `async`) as
well as their own; see [edge rules](./edge-rules.md#matching).

Previews serve the protocols production serves: its WebSocket and streaming
settings follow on every head, and a preview starts with production's CPU.

A service the PR adds takes the bound app's access and egress gates, which
follow the bound app's changes, its project's organization, and the visibility
production would give it, so a service without ports stays internal. It takes
no declared-route contract: the bound app's routes are another service's.

Preview apps cannot have custom domains; attach the domain to the production
app.

## Credentials never reach preview code

Under consumer auth, a preview accepts the production app's consumer keys, so
clients call it with the keys they already hold. The preview app never sees
those keys, nor a password or API key a gate verified: the gateway removes
`Authorization` before the request reaches it.

## Open the private deployment in a browser

An app administrator can share a serving single-app PR preview protected by
Gregale's key or password gate:

1. Open the exact deployment in the dashboard, or choose **Open verified
   preview** on the MCP review card.
2. Choose **Create browser link**.
3. Open that link once in the browser or in a Playwright browser context and
   choose **Open preview**.

The browser can then make GET and HEAD requests on the deployment-specific
hostname. For a smoke test, read the gateway's `X-Faas-Deployment-Id` header
from the application's response and compare it with the deployment ID you
expected.

A new push does not move an existing browser session to the newer release.
Access ends when the deployment stops serving, the preview closes, the link
expires (up to 30 minutes), or an administrator chooses **Revoke browser
access**. Replacing a link also ends access through the previous link.
App-level and network access rules still apply.

## Share one verified route

Open the verified deployment in the Gregale dashboard and choose **Share
verified preview**. App administrators can create a link to the verified
GET route for up to 30 minutes. A reviewer can load the route's HTTP status,
bounded text response, commit SHA, and deployment ID in their browser. The
link is tied to that deployment for as long as it can serve. Replace or
revoke the link from the deployment page.

For a scripted check, use the verified path and exact deployment ID:

```sh
gregale --json preview request pr-42-shop-api --head "$PR_HEAD_SHA" --deployment "$DEPLOYMENT_ID" --path /healthz
```

The CLI and `gregale_request_preview` require deploy access. MCP takes the
production parent `app`, root `preview`, `head`, `deployment_id`, and `path`.
After the head advances, CLI and MCP can request a serving deployment's
automatically verified route or its previously shared route. They return an
error once that deployment stops serving. Response bodies are bounded and
are application data.

## Review a preview in chat

Pass the GitHub PR URL as `pull_request_url` to `gregale_get_preview` on the
default MCP connection. MCP Apps clients open a review card for single-app
previews. If multiple authorized apps match the PR, choose one and include its
slug as `app`. Refresh the card to check progress or switch explicitly to a
newer release. Its links identify the commit and deployment shown on the card.
See [Gregale MCP preview review](mcp.md#review-a-pr-preview-in-chat).

## Related

- [Verify a PR preview's response](pr-preview-verify.md)
- [Debug a PR preview request](pr-preview-debug.md)
- [PR preview environments](preview-environments.md#access-and-egress-gates)
