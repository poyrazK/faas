# agent-seller-node

Sell a hosted agent to your own customers. Your site signs the customer in
and opens a page where the customer starts runs, reads results and sees what
each run cost. Gregale hosts that page and runs the agent.

This starter is a preview. Your account needs agents, agent offers and API
monetization.

## What is here

| File | |
|---|---|
| `server.js` | Your site: a sign-in and a button that opens the customer's agents page |
| `gregale.js` | The API call that makes the single-use link |
| `agent.json` | The agent: it reviews a contract. Change the prompt to your task |
| `inputs.schema.json` | What a customer sends to a run; the page makes a form from it |

## Set up

Follow the [seller guide](https://gregale.dev/docs/sell-agents), or run:

```sh
# 1. The agent. Put the ID of your OpenAI integration in agent.json first.
curl -fsS -X POST https://api.gregale.dev/v1/agents \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "content-type: application/json" -d @agent.json

# 2. Its price, and what customers may send.
gregale agent offer set contract-review --title "Contract review" --price 2.50 \
  --input-schema inputs.schema.json --customer-start

# 3. A plan with the agent, and a customer on it.
gregale api tenant plan create --name team --currency USD --price-millicents 0
gregale agent offer plan set contract-review --plan team --included-runs 5
gregale api tenant create --external-ref acme --name "Acme"
gregale api tenant plan set --id <tenant-id> --plan team

# 4. This site.
gregale deploy --template agent-seller-node --name <slug> --no-require-authn
gregale env set --app <slug> SELLER_API_KEY=<key with deploy:write> \
  CUSTOMERS='{"acme":"<tenant-id>"}' DEMO_PASSWORD=<a long random password> --restart
```

Open the site, sign in as `acme` with your demo password, and choose **Open
your agents**.

## Before real customers use it

- Replace `customerOf` in `server.js` with your own login. It decides whose
  agents, results and bill the browser gets.
- Give the page your name, logo and color with `gregale agent offer page set`.
- Keep `SELLER_API_KEY` on the server. It can change your account.

## Settings

| Setting | |
|---|---|
| `SELLER_API_KEY` | A Gregale API key with `deploy:write` |
| `CUSTOMERS` | JSON object: customer name to platform tenant ID |
| `DEMO_PASSWORD` | Password of the demo sign-in; nobody can sign in without it |
| `SELLER_NAME` | Your name on this site and the page; leave it out to use the name from `page set` |
| `CUSTOMER_KEYS` | `1` when the offer uses `--model-key customer`, so the page can store the key |
| `CUSTOMER_ACCOUNTS` | `1` when the offer uses `--connect`, so the customer can connect that account on the page |
| `GREGALE_API_URL` | The Gregale API; defaults to `https://api.gregale.dev` |

## Test

```sh
npm test
```
