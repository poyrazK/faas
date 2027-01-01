# AI models supplied by Gregale

How an operator offers AI models that customers call without a provider
account ([ADR-20261223123851](../adr/20261223123851-gregale-supplied-models.md)).
Everything is off until the last step.

## Before you start

- A host with an OpenAI-compatible API and **written permission to resell** its
  models. Anthropic's and OpenAI's terms restrict resale.
- A separate account at that host, with its own spending limit. Every
  customer's calls use its key.

## Set up

1. Release `apid`, `outboundd` and the CLIs with this feature.
2. Add the supplier. The key is read from stdin and sealed; it is never shown.

   ```sh
   gregalectl auth step-up
   gregalectl ai-models supplier --name <host> --origin https://<host-api> \
     --resale-approval "<contract reference>" --daily-limit 50 --key-stdin --enabled
   ```

   `--origin` leaves out `/v1`. A new origin needs a new key.
3. Add each model at the supplier's price. There is no markup.

   ```sh
   gregalectl ai-models model --name <public-name> --supplier <host> \
     --supplier-model <its-name> --input 0.60 --cached-input 0.10 --output 2.40 \
     --context 128000 --max-output 16384 --enabled
   ```

   If the host ignores `max_tokens`, pass
   `--output-limit-field max_completion_tokens`. Check that a call with a small
   limit stops at it: the limit bounds what one call can cost.
4. Set the monthly allowances. They start at 0.

   ```sh
   gregalectl ai-models allowances --hobby 0 --pro 0 --scale 0
   ```
5. To sell credit, create one **one-time** Polar product per pack, priced in USD
   without discounts, and set the packs in `/etc/faas/sealed.env` (apid) and
   `/etc/faas/secrets/meterd/billing.env` (meterd):

   ```sh
   FAAS_POLAR_AI_CREDIT_PACKS=1000=<product-id>,5000=<product-id>
   ```

   The number is the price in cents and the credit it buys. Both daemons refuse
   to start if a product's price differs.
6. Turn on the `gregale_models` platform flag for one account and make a call.

## Customers

```sh
gregale ai models
gregale add ai --app <slug> --provider gregale
gregale ai credit
gregale ai credit buy --amount 10
```

An app that already has `OPENAI_` settings keeps them; it reaches Gregale models
at `$GREGALE_AI_GREGALE_BASE_URL/v1`.

## Stop it

- One model or supplier: run its command again without `--enabled`, with all its
  other settings: the command replaces them. The next call is refused.
- Everything: turn off `gregale_models`. Credit is kept.

## Money

- Calls spend the month's allowance, then credit. With nothing left a call is
  refused with `402 gregale_model_credit_exhausted`; one whose worst case does
  not fit what is left, with `429 outbound_ai_reservation_exceeds_budget`; one
  that must wait for calls in flight, with `429 gregale_model_credit_held`.
- `--daily-limit` counts finished calls across all accounts, so calls already
  running can pass it.
- `gregalectl ai-models list` shows what each supplier cost today. Compare it
  with the supplier's invoice; a price rise there costs Gregale until the model
  is updated.
- A Polar refund takes back the same share of the credit. Credit already spent
  becomes a negative balance, which unused allowance repays.
- `gregalectl ai-models grant` adds credit by hand. The same account, amount and
  note count once, and the command says when nothing was added.
- An audit event `ai_model.credit_purchase_unmatched` is a paid pack whose
  account no longer exists: refund the order.

## Warnings

meterd emails an account when 20% of its allowance and credit is left, and
again at 1%. `meterd_ai_model_balance_notices_total` counts the emails.
Lowering an allowance can put accounts under those marks, and they are emailed.

Operators get five alerts, each with a section in the
[AI gateway runbook](../runbooks/FaasAIGateway.md#gregale-supplied-models):

| Alert | Severity | Meaning |
| --- | --- | --- |
| `FaasAIModelSupplierRefusing` | page | the supplier refuses Gregale's key, balance or model name |
| `FaasAIModelSupplierPaused` | page | the daily limit is reached; its models are off until midnight UTC |
| `FaasAIModelSupplierNearDailyLimit` | warn | 80% of the daily limit is used |
| `FaasAIModelSupplierFailing` | warn | over 20% of calls fail or hit the supplier's rate limit |
| `FaasAIModelCreditUnmatched` | warn | a paid credit pack matched no account |
