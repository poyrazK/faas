# ADR-20261223163000: Put an agent on any site or app

- **Status:** accepted (owner decisions 2026-12-23); slices 1 and 2 built
- **Date:** 2026-12-23
- **Amends:** ADR-20261030125501 and ADR-20261027090010 on one point: owner
  decision D2 ("Gregale supplies the platform around the loop, not the loop")
  no longer covers this product
- **Builds on:** ADR-991 and ADR-20261208115402 (AI gateway),
  ADR-20261211080000 (durable agent loop in the SDK)
- **Related:** ADR-20261222164500 (agents sold to customers) and
  ADR-20261223120000 (agents as code), both on their own branches

## Context

A developer who wants an agent on their website today writes the server, the
chat window, the conversation storage, visitor limits and a proxy that hides
the model key. Hosted agents do not help: harness runs are background tasks,
and both agent shapes are internal.

The goal: one agent, one URL, usable from a website, a desktop or mobile app,
or any HTTP client, live within minutes of having an idea.

## Owner decisions (2026-12-23)

1. **Gregale ships a default agent loop** for this product.
2. **No free model usage.** Gregale gives no AI credits; every agent runs on
   its developer's own key. (The first decision that day was a small
   Gregale-paid trial. The owner dropped it before anything was built.)
3. **Web first.** The hosted chat page covers desktop and mobile through a
   webview.
4. **The AI gateway is the only path to a model.** Customers bring their key
   first; models billed by Gregale come later.
5. **The gateway opens to Free for agents only,** with low limits.

## Decision

### 1. An agent is an ordinary app

The agent is a Gregale app built from a starter, `web-agent`. The loop, the
chat page and the script tag are files in the developer's project.

- It needs no new daemon, table, public listener or conversation store.
- An idle agent parks, like any app, and costs nothing.
- Deploys, rollbacks, previews, logs, custom domains, edge rules and billing
  already work.
- The developer can change any part, and can leave.

This replaces the plan first discussed with the owner, which used stateless
agents. Their inbox takes messages through a realtime consumer group and
leaves the answer in Postgres, so a browser cannot receive tokens as the model
writes them. A chat message is one short request that streams its own answer.
Work that outlives a request can still use workflows or stateless agents.

### 2. The conversation is held by the client, signed

Each answer ends with a `state`: the conversation's text and its counters,
under an HMAC with the app's `AGENT_SECRET`. The client sends it back with the
next message.

- Any instance can continue any conversation, and no database is needed.
- A visitor cannot invent what the agent said earlier.
- A visitor can replay an older state. That repeats a conversation they already
  had, so a counter in the state is not a spend limit.
- Only text is kept between messages. Tool results and thinking blocks are used
  within one message. Tool results may hold data the visitor should not see,
  and thinking blocks are refused when the prompt around them changes, which a
  deploy can do in the middle of a conversation.

### 3. Who may use it

- **Sites.** The chat runs in a frame on the agent's own origin.
  `frame-ancestors` lists the allowed sites and the browser enforces it. The
  chat route sends no CORS headers and requires a JSON body, so a page on
  another site cannot call it.
- **Everything else** (scripts, desktop and mobile apps) cannot be verified by
  origin. The limits below are what protects the developer there.
- **A visitor is a network address,** hashed with the app's secret, IPv6 by
  /64. A cookie would let a visitor start over by clearing it. The cost is that
  people behind one address share limits.

### 4. The AI gateway does the metering

The app sets these headers itself. The browser never sees a key and cannot set
the model or any header.

| Agent | Gateway |
|---|---|
| Visitor | `X-Gregale-AI-User`: the per-user daily token cap |
| One message with its tool calls | `X-Gregale-AI-Trace`: limits on calls, cost and repeated tool calls |
| Agent and surface | `X-Gregale-AI-Tags` |
| The whole agent | The integration's daily and monthly caps |

- **One trace per message, never per conversation.** Trace limits do not reset,
  so a long conversation would lock itself for good.
- **Hard limits live in the gateway.** The app's own counters are in memory;
  they start over when it parks and are separate in each instance.
- **Refusals become chat.** The visitor reads "I've reached my limit", and the
  cause goes to the app's log.
- **The semantic cache stays off by default,** since it can serve an old answer
  about live data.
- **The prompt has one owner.** It is a file released with the app. Managed
  prompts would add a second rollback for the same text.
- **The default model needs a price in the catalog.** Under a cost cap the
  gateway refuses a model without one. That is why the starter names
  `claude-opus-5-5`: on 2026-12-23 the catalog has no price for
  `claude-opus-5-6`. A test compares the two.

### 5. Tools are read-only for anonymous visitors

The starter's tools run on the server and take untrusted input. Tools that
change something wait for slice 4, where they run in the visitor's own page
with the visitor's own sign-in and confirmation.

## Slices

1. **The starter** (built): loop, chat page, script tag, limits, gateway
   headers, docs.
2. **One command** (built): `gregale agent create <name>` writes the starter,
   reserves the app, sets up the gateway and its caps, creates the secret,
   deploys, and prints the URL and the script tag.
   - It checks the directory, name, plan and key before it changes anything,
     and running it again continues an unfinished run.
   - Each agent gets an AI integration of its own, because the caps belong to
     the integration. They are set before the deploy, so an agent is never live
     without them. `--integration` uses a shared one and leaves its caps alone.
   - It turns on the gateway's request log (metadata, no messages), which
     `gregale ai traces` reads.
   - There is no `agent model` command: `agent.json` names the model, and
     running `agent create` again with a key flag replaces the key.
   - The command is separate from the `agents` command, which belongs to
     hosted agents (internal when this was written, beta since #9234).
3. **Free plan (built, switched off).** The gateway on Free for agents only
   (decision 5), with the developer's key. Limits (owner, 2026-12-23): 1 agent
   (Free's app limit), 1 AI integration, 1,000 model calls a day, 2 at the
   same time.
   - The platform flag `ai_gateway_free_agents` releases it. It is off by
     default, and `ai_gateway` stays the kill switch.
   - "Agent" means an app that calls Claude's `/v1/messages` at Anthropic's own
     origin. The gateway cannot tell an agent from any other app that does so.
   - outboundd decides every call, so the API's checks are not the only gate.
     It refuses access tokens, replays, Runs, agent runs, evaluations, other
     providers and other paths, and turns off content capture, log export and
     online evaluation.
   - The API opens only what `agent create` and its limits need: the
     integration and its AI policy, prices, usage, traces and budget alerts.
   - An account that moves down to Free keeps its oldest AI integration only.
     A moderation check set to block on error keeps blocking, because dropping
     a safety setting silently is worse; the content policy endpoint is open
     on Free for policies without moderation, so the developer can turn it off.
   - Turning AI on for an ordinary integration counts as creating an AI one,
     under the same account lock.
   - The daily count belongs to the integration, so deleting and creating it
     again starts a new one. The provider bills the developer's own key, so
     this costs Gregale only the proxying.
4. **In-page tools and signed-in users.** `agent.tool(name, fn)` in the page, a
   React component and hook, and a token from the site's backend that names the
   user.
5. **Gateway in previews,** so an agent in a pull request is capped too.
6. **More places:** knowledge from a URL, Slack and Discord, native SDKs.

## Consequences

- Agents already created do not get later fixes to the starter by themselves.
  An update path is still needed before this is announced.
- A developer needs a provider key before the first agent answers, and until
  the slice 3 flag is on, a paid plan for the gateway.
- The starter supports Claude only. Other providers can follow through the
  gateway's OpenAI-format routes.

## Rejected alternatives

- **A hosted, multi-tenant agent service with an ID in the script tag.** It
  needs a public ingress, a conversation store and tenant isolation that apps
  already have. It can come later behind the same script tag.
- **Calling the gateway from the browser with a short-lived token.** The
  visitor could then change the prompt and the model.
- **A managed Postgres per agent.** It costs setup time and is not available on
  Free.
