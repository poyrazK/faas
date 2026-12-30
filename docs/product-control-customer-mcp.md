# Connect an AI agent to a product (MCP)

A product sold with [Product Control](product-control.md) can serve an MCP
server, so a customer's AI agent starts the product's features and follows
their runs as tools. This page is for the two people involved: the seller, who
turns the server on, and the customer, who connects an agent to it. The
examples use a product app named `exports`.

This is internal, like Product Control itself, and also needs the operator's
`product_control_customer_mcp_enabled` setting. While that is off, a catalog
with an `mcp` block is refused with `product_customer_mcp_unavailable`.

## Seller: turn the server on

1. Add `"mcp": {}` to the catalog and apply it. The catalog must name an
   `auth_app`.

   ```sh
   gregale product apply --app exports --file product.json
   ```

2. Within 30 seconds the server answers on the app's own address and on each
   verified custom domain:

   ```text
   https://exports.gregale.dev/mcp
   https://<your verified custom domain>/mcp
   ```

   If your app already serves `/mcp`, name another path that ends in `/mcp`,
   such as `"mcp": {"path": "/agents/mcp"}`. Only that one path is taken.
   Previews and deployment URLs do not serve it.

3. To let customers sign in instead of pasting a key, list every address they
   connect to on the catalog's Auth app:

   ```sh
   gregale auth config <auth app> --oauth-server on --oauth-registration on \
     --oauth-org-resources https://exports.gregale.dev/mcp
   ```

   Skip this step if keys are enough. [Product Control](product-control.md#let-your-customers-ai-agents-use-the-product-mcp)
   has the details, including the one-time redeploy of an older Auth app.

Then give your customers the address and the section below.

## Customer: connect with a key

Create a key in the product's portal (workspace owners and admins can). Give
it `work:run` to let the agent start work, or `work:read` alone to let it only
follow runs. A key with `work:run` can always read runs too. Narrow it
further with a feature list and monthly caps; see
[Customer API keys](product-control.md#customer-api-keys). The secret
(`gpk_…`) is shown once.

**Claude Code**

```sh
claude mcp add --transport http exports https://exports.gregale.dev/mcp \
  --header "Authorization: Bearer gpk_YOUR_KEY"
```

**Cursor** (`.cursor/mcp.json`) and other clients that take a JSON entry:

```json
{
  "mcpServers": {
    "exports": {
      "url": "https://exports.gregale.dev/mcp",
      "headers": {"Authorization": "Bearer gpk_YOUR_KEY"}
    }
  }
}
```

Any client that speaks Streamable HTTP and can send an `Authorization`
header works the same way. Keep the key out of files you commit.

## Customer: connect by signing in

If the seller set up sign-in, add the address with no key. The client opens
the product's sign-in and consent pages, and the agent then acts as you: your
role in the workspace decides its tools, as it does in the portal.

```sh
claude mcp add --transport http exports https://exports.gregale.dev/mcp
```

If you belong to several workspaces the server answers
`product_customer_mcp_workspace_required` with the address of each. Connect
to the one you want:

```text
https://exports.gregale.dev/mcp?workspace=<id>
```

## What the agent sees

| Tool | Needs | What it does |
| --- | --- | --- |
| `get_product` | any access | The workspace's plan and, for each feature, the price of the next run and the starts and units left this month. |
| `list_runs` | `work:read` | The workspace's recent runs, newest first. |
| `get_run` | `work:read` | One run: its state, progress and, once it has succeeded, its result. |
| `cancel_run` | `work:run` | Asks to cancel a run that has not finished. A run that already succeeded stays charged. |
| `start_<feature>` | `work:run` | Starts one run of that feature. There is one such tool for each feature of the plan that the key may start. |

The tools follow the plan as it is at each request, so a plan change, a key's
feature list or a narrowed role shows up on the agent's next call.

Amounts are millicents: `100000` is 1.00 of the product's currency.

## Starting a run

Every start is a paid action, and the agent has to state the most it accepts
to pay:

| Argument | Required | Meaning |
| --- | --- | --- |
| `input` | yes | The feature's input, in the shape the tool's schema shows. |
| `max_price_millicents` | yes | The most this run may charge. |
| `max_units` | usage-priced features only | The most units the run may bill. |
| `idempotency_key` | no | Up to 128 bytes. Repeat it to retry safely. |

The run starts only if its highest possible charge is at or below
`max_price_millicents`. Otherwise nothing starts, nothing is charged, and the
answer names the charge so the agent (or you) can decide to accept it. A
usage-priced run bills the units it reports, so the real charge can be lower
than that figure and never higher.

A start answers at once with a `run_id`. The agent calls `get_run` with it
until the state is `succeeded`, `failed` or `cancelled`.

Passing the same `idempotency_key` again returns the same run and charges
nothing twice. Use it whenever the agent may retry after a timeout.

## Limits that apply

Everything that limits the customer API limits the agent in the same way:

- The key's permissions, cut to what its creator's role holds today.
- The key's feature list: a feature outside it has no start tool.
- The plan's monthly allowance, and the key's own `monthly_starts` and
  `monthly_units` caps.
- Sign-in runs belong to no key, so key caps do not apply to them; the plan's
  allowance does.

## When it does not work

A refused tool call answers with the code, a title and a detail the agent can
read.

| Answer | Meaning | What to do |
| --- | --- | --- |
| 404 on the address | The catalog has no `mcp` block, the change has not reached the address yet, or the address is a preview. | Seller: apply the catalog and wait 30 seconds. |
| 401 `product_customer_auth` | No key was sent and no sign-in happened, or the sign-in expired or was for another address. | Send a key, or sign in again. |
| 401 `product_key_invalid` | The key is unknown, expired, revoked or for another product. | Create or rotate a key in the portal. |
| `product_customer_mcp_sign_in_unavailable` | This address is not on the Auth app's sign-in list. | Seller: add it with `--oauth-org-resources`. Keys still work. |
| `product_customer_mcp_workspace_required` | The member belongs to several workspaces. | Connect to the address the answer lists for the workspace. |
| No `start_` tools | The key lacks `work:run`, its feature list excludes them, or the plan has no features. | Check the key in the portal; call `get_product`. |
| "Not started: this run can charge up to …" | The charge is above `max_price_millicents`. | Call again with the amount named, if you accept it. |
| 403 `product_key_feature_denied` | The key may not start this feature. | Use a key that lists it. |
| 429 `operation_limit_exceeded` | The plan's allowance or the key's monthly cap is used up. The detail names which. | Wait for the next UTC month, or raise the cap or plan. |
| 429 on every request | Too many failed sign-ins from this client address. | Fix the key, then wait a minute. |

The seller can see which key started a run in its details, and revoke any
customer's key:

```sh
gregale product customers keys --app exports --tenant TENANT_UUID
gregale product customers revoke-key --app exports --tenant TENANT_UUID --id KEY_UUID
```
