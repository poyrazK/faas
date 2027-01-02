# ADR-20261223163000: Put an agent on any site or app

- **Status:** accepted (owner decisions 2026-12-23); slices 1 to 4, learning from a site, Gregale-supplied models and React support built; slice 11 (create without a CLI, live settings) built, internal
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

### 5. Tools that change something run in the visitor's page

Tools on the server (`tools.js`) take untrusted input and stay read-only. A
tool that changes something is a function of the site's page, with the
visitor's own session, so the agent can do only what the visitor can.

- **The page defines the tool** with `agent.tool(name, about, fn)`, next to the
  function. The app checks names, sizes and shapes. A visitor who calls the
  route directly can describe any tool, which reaches only their own chat, as
  their messages do.
- **The visitor approves each call by default.** The card shows the values the
  function will get, never the model's description of them. `readOnly: true`
  turns the question off. The unsafe direction is the one that needs typing.
- **The answer pauses instead of holding a connection.** The stream ends with
  the calls and a new `state`, and a second request brings the results. Any
  instance can continue it, and the app can park while the visitor decides.
- **The paused part is encrypted** (AES-256-GCM, a key derived from
  `AGENT_SECRET`), unlike the rest of the state. It holds thinking blocks and
  the results of server tools.
- **One message keeps one trace and one model-call count** across its requests,
  so replaying a paused state runs into the gateway's trace limits.
- **A call never runs twice by itself.** The browser records it before it
  starts. If the page went away, the agent is told that it probably finished.
  If the visitor writes something else instead, the conversation records what
  the page was asked to do.
- **Page and chat talk over a `MessageChannel`** that only a document from the
  agent's origin receives. `frame-ancestors` already limits the other side.

### 6. The site's backend says who is signed in

The backend signs a JWT (HS256, `sub` and `exp`, at most a day) with
`AGENT_USER_SECRET`, a second secret, so the site never holds the one that
signs conversations.

- Server tools get the user. The model gets only the name, quoted as data, and
  tools marked `signedIn` are not offered to anonymous visitors. No tool needs
  to take a user ID from the model.
- Limits then count per user, not per network address.
- An anonymous chat may continue after sign-in. A signed-in chat continues only
  with the same user; the chat page clears it for anyone else.
- A bad or expired token is refused. Falling back to anonymous would hide a
  broken setup.

### 7. An agent is updated from the CLI, never by itself

The files belong to the developer, so `gregale agent update` changes them only
when asked, and deploying stays a separate step.

- **No version is stored in the project.** The CLI carries the fingerprint of
  every version each file has had. A file that matches one is only old; any
  other is the developer's change. A lost or edited marker cannot mislead it.
- **Three owners.** `agent.json`, `agent.md` and `knowledge/` are the
  developer's and never touched. `tools.js`, `package.json`, `chat.css` and
  similar files are updated until the developer changes them. The rest is the
  agent's code, which works only as a set, so one changed file stops the whole
  update unless `--replace-changed` is given, which keeps a copy.
- **Limits moved to `agent.json`,** so changing one does not mean editing code.
- A test fails when the starter changes and the history does not.

### 8. The agent learns a site from its public pages, on the developer's machine

`gregale agent create --site` reads the site, and `gregale agent knowledge
import` refreshes it. The pages become text files in `knowledge/site/`.

- **The CLI reads the site, not the platform.** There is no crawler to run or
  to abuse, no model call and no cost. The developer sees every file before the
  agent uses it, and Git keeps them.
- **The agent searches the pages; the prompt lists only their titles.** Sending
  every page with every message would spend a visitor's daily tokens in a few
  answers. The search is word matching in the app's memory, enough for the 100
  pages read by default and 1,000 at most.
- **A refresh loses nothing.** `pages.json` holds a fingerprint of each file, so
  a file the developer edited or deleted stays that way. A file goes only when
  the site says the page is gone, not when it failed to load.
- **It reads like a polite visitor:** one site, `robots.txt`, `noindex`, four
  requests at a time, a name of its own, no JavaScript.
- **Page text is information, not instructions,** and the prompt says so. It may
  still mislead the agent, so the chat links only to addresses on the
  developer's own sites.
- A site that cannot be read is a warning: the agent works without it.

Decision 14 adds a second way, for people without a CLI.

### 9. An agent can run on a model Gregale supplies

`gregale agent create --model <name>` accepts a Claude model, or a chat model of
ADR-20261223123851, which needs no provider key.

- **One loop, two formats.** Supplied models speak the OpenAI chat format. The
  starter translates at the edge (`openai-format.js`), so the loop, the page
  tools and signed conversations stay the same. `provider` in `agent.json`
  chooses: `anthropic` (the default), `gregale` or `openai`.
- **The cap is per agent, in tokens.** Supplied models have one integration per
  account, so its cost cap would stop every app. The CLI turns `--daily-cost`
  into tokens at the model's highest price, so the real cost can only be lower.
- **The visitor cap is per integration.** It is set only when the agent is the
  account's first use of supplied models, or when asked for by flag.
- An account without allowance or credit is refused before anything changes.
- Claude stays the default. Free stays on the developer's own key, because
  supplied models are for paid plans.

### 10. React support is part of the Node SDK

`@gregale/sdk-node/agent/react` exports `GregaleAgent` and `useAgentTool`. It
adds the same script tag, so there is one chat to keep up to date and it is
updated with the agent. A tool lives as long as the component that offers it. A
package of its own would need another name to publish and version for about a
hundred lines. Site builders need no plugin: each has a place for the line, and
`docs/add-agent-to-site.md` names it.

### 11. Other places use the same app

`gregale agent connect slack|discord|mcp`. Each place is a route of the agent's
own app and one file of the starter, so the knowledge, tools, limits and caps
are the same and nothing new runs on the platform.

- **The place keeps the conversation.** The agent reads the Slack thread each
  time. A Discord command arrives without the messages around it, so each
  `/ask` stands alone.
- **The app hands work to itself.** Slack and Discord want an answer within three
  seconds. The app acknowledges, then sends itself the message in a second
  request, signed with `AGENT_SECRET`, that stays open until the answer is
  posted. Work after a response would stop, because an app without a request is
  paused. Async invocations would do the same but are not on Free and need an
  API key in the app. If the app cannot reach itself, it answers in place.
- **Discord by command, not by bot connection.** A bot that reads messages holds
  a WebSocket open, so the app could never park.
- **Setup asks for as little as possible.** Slack gets a link with the whole app
  description. Discord's bot token sets the address and the command, and is not
  stored: the running agent needs only the public key.
- **An answer notifies nobody.** Slack markup is escaped and Discord mentions are
  off, whatever the model wrote. Bots are ignored, so two agents cannot talk
  to each other without end.
- **MCP gives knowledge, not answers.** Another AI app brings its own model, so
  `search` and `fetch` cost the developer no model call. A tool for asking
  the agent would let anyone's AI spend the developer's budget. It is off until
  asked for, because it makes all of `knowledge/` readable at once. Tools need
  `public: true`, because no model of the developer's stands in front of them.
- **MCP is written out, not taken from the SDK.** Revision 2026-07-28 has no
  sessions, and this server has three methods. It also answers clients of the
  older revisions from 2025-03-26 on.

### 12. A server tool can wait for the visitor's yes

`approve: true` on a tool in `tools.js`. It reuses decision 5: the answer
pauses, the chat shows the card, and a second request brings the decision.

- **Only an exact `approved: true` for that call runs it.** What the tool is and
  what it gets come from the encrypted part of the state, so a visitor can say
  yes or no but cannot change the values.
- **A yes sent twice acts once.** An instance remembers the calls it ran. Another
  instance cannot know, so the tool gets a key that is the same for the same
  call, to pass on as an idempotency key.
- **Closing the page does not stop an action halfway.**
- **An action is never forgotten.** The browser gets a new state right after the
  action, before the model speaks. If the answer then fails, the next message
  tells the model what was done, so it does not do it again. The last model
  call of an answer runs no tools, because nothing could report the result.
- **Only where there is a button.** Slack, Discord and MCP are not offered
  these tools.

### 13. A chat can reach a person, and the owner sees what was missed

- **Handing over is a tool that needs approval** (decision 12), so the visitor
  sees the address and the summary before their chat goes to the team.
- **It uses what exists:** the agent's Slack bot, or Gregale email with the
  visitor's address as Reply-To. By default mail goes to the owner's own
  verified address from the account's test domain, which needs no DNS. A
  `--from` must be on one of the account's verified email domains.
- **One visitor cannot use up everybody's handovers:** 3 an hour each, inside the
  agent's own limit. One that could not be sent does not count.
- **Questions are not saved unless the owner asks,** the chat then says so, and
  they are deleted before they are 30 days old. The daily cron that deletes
  them is created before saving starts.
- **One object per answer in a private bucket of the app.** Nothing has to be
  read before it is written, and the CLI finds the unanswered ones by name.
  Lifecycle rules would replace the cron but are still in preview. The bucket
  holds nothing else: setup refuses one that has other files, and the cleanup
  only deletes names the agent writes.
- **A gap is saved even when the answer does not finish.** The whole answer
  replaces it later.
- **The model reports a gap with a tool,** `note_unanswered`, and words the
  question without personal data. That costs a model call only when there is a
  gap. Judging every answer afterwards would cost one each time.
- **The list is text from strangers.** The CLI removes control characters, and
  its help tells agents not to follow it.
- Bucket bindings and email need a paid plan, so on Free a chat can be handed
  over in Slack only and questions are not saved. Both work in the website's
  chat only.

### 14. An agent can be made without a CLI

`POST /v1/web-agents` takes a website's address and an Anthropic key, and
answers with the script tag. It is what a dashboard screen calls.

- **It is still an ordinary app from the starter** (decision 1), so its owner
  can later add tools or take the code over. apid packs the starter that its
  release ships with.
- **apid calls its own API as the caller.** Creating the app, the integration,
  the key, the caps, the secrets and the deploy are the calls the CLI makes, so
  every permission, plan limit and audit record applies and there is no second
  copy of them. The key goes only to the endpoint that seals it.
- **Repeating the call continues or returns the agent.** Each step looks first
  whether it was done. The caps are set before the key is stored and before the
  deploy. An app that this account made for something else is refused.
- **Claude with the owner's own key or integration only.** Models that Gregale
  supplies can follow.
- **Gregale reads the site, once, when its owner asks.** Without a CLI there is
  no developer's machine to do it. This changes decision 8 and part of a
  rejected alternative for these agents only. The reasons against a crawler are
  met in this way:
  - no schedule: each read is one request by a signed-in, verified account;
  - at most 20 reads an hour for an account, 4 at once in a control plane,
    100 pages, 2 MB of text and 25 seconds each;
  - it connects only to public addresses, checked at each connection and after
    each redirect, on ports 80 and 443 only;
  - `robots.txt`, `noindex`, one site, four requests at a time and the reader's
    own name, as in the CLI.
- A page that does not answer this time keeps the text it had.
- **`POST …/web-agent/update` deploys the newest starter,** only while the
  newest deployment is one Gregale made. An owner's own files are never
  replaced.

### 15. Settings change without a deploy

The name, greeting, color, instructions, model, allowed sites, answers to
common questions, and the site's pages live in Postgres. The running agent
picks them up within seconds. `gregale agent settings` and
`/v1/apps/{slug}/web-agent` change them, also for an agent the CLI made.

- **The agent asks; nothing is pushed.** When a visitor uses it and its last
  look is over 5 seconds old, it asks `GET /v1/runtime/web-agent` with its
  workload token (audience `gregale:web-agents`) and an ETag. A parked agent
  asks when it wakes. The token names the app, so an agent reads only its own.
- **A setting there comes before the files; an empty one leaves it to them.**
  So a deploy never undoes a change made in the dashboard, and removing the
  setting gives it back to `agent.json` or `agent.md`.
- **A visitor never depends on it.** The look has 2 seconds. When it fails, or
  the settings do not work, the agent goes on with what it has and logs why.
- **The endpoint for the running agent does not belong to the capability** but to
  the core `apps` one, which is always on.
  Turning the capability off stops changes; it does not change an agent that
  visitors use.
- **Code stays in the files.** Tools, limits and Slack or Discord are not live
  settings.
- **Every change keeps the state before it,** up to 50, and restoring one is a
  new revision. Changes to one agent are made one after another.
- A changed prompt ends an answer that waits for a visitor's approval, as a
  deploy does. The visitor is asked to send the message again.
- The agent records which revision it last read, so its owner can see whether
  visitors get a change. An agent from before this needs one
  `gregale agent update` and a deploy.

### 16. An owner can test a change before visitors get it

An agent keeps up to 20 test questions, each with what a good answer says in
the owner's words. A run asks all of them with changed settings.

- **The running agent answers, not Gregale.** It has the model key, the files
  and the tools, so an answer is the one a visitor would get. apid stores the
  run, then calls the agent's `POST /v1/tests` through an async invocation with
  only the run's ID. The agent reads the run at
  `/v1/runtime/web-agent/test-runs/{run}` with its workload token, builds a
  second agent from the tested settings in memory, and reports each result.
  Visitors keep the settings they have.
- **Nobody else can start a run.** The gateway removes the invocation header
  from outside requests, the first call claims the run, and a run of another
  app is not found.
- **Each question is a request of its own,** three at a time, handed on as
  Slack messages are (decision 11), so no request is open for long. A run that
  reports nothing for 10 minutes ends. An agent runs one at a time, an account 20 an
  hour.
- **The agent's model judges.** It gets the question, the answer and what is
  expected as data, and says pass or fail with a reason. Without an
  expectation, the answer must answer the question and not say that the agent
  does not know. A model can judge wrongly, so the owner sees every answer.
- **The owner pays for it like for visitors,** within the integration's daily
  cap, tagged `surface=test`. Each question counts as a visitor of its own.
- **A model that did not answer is an error, not a failed test.** Neither
  publishes anything.
- **`publish` gives visitors the tested settings when all pass,** in the same
  transaction as the last result, and only if nobody changed the settings since
  the run began.
- Tools marked `signedIn` or `approve` are not offered, as in Slack. Other
  tools of the owner do run. The page's tools, the handover and the note about
  missed questions are not part of a test.
- It needs a plan with async invocations, so Free has no tests.

### 17. An assistant can make the agent

The management MCP server has a `web-agents` toolset: create an agent from a
site's address, read it, change it, test it, and ask for its key. Claude,
ChatGPT or Cursor can do the whole setup for their user.

- **The key never passes through the assistant.** `POST /v1/web-agents` accepts
  `key_later`: the agent is deployed with its caps and an integration without a
  key, and says that it cannot answer. `POST …/web-agent/key-requests` then
  opens the one-time page of ADR-20261026174727 for its owner. The value goes
  to the integration, sealed, and not to the app.
- **Only the integration made for this agent can get a key this way.** One that
  other apps use keeps its key.
- **It is a toolset of its own,** found through the tool search, because every
  tool in `core` costs each connection context.

### 18. An agent can use a service without code

`gregale agent tools connect` names an MCP server or an OpenAPI 3 file, and the
owner picks the actions the agent may use (owner, 2027-01-01).

- **What was chosen is kept.** An action's description and inputs are stored as
  they were at that moment. A service cannot add a tool, or change what the
  model is told about one, until its owner connects it again.
- **An action asks the visitor first,** as in decision 12, unless an MCP server
  marks it as a read, the API's method is GET, or the owner says that it changes
  nothing.
- **Values of the signed-in visitor are set, not asked.** `--user-field
  customer_id=user.id` takes the input out of what the model sees and fills it
  from the signed token (decision 6), so a visitor cannot ask for someone
  else's orders.
- **The key stays in the gateway.** Gregale makes an outbound integration for
  the service, which allows only the methods and paths of the chosen actions,
  and the agent calls the relay. A key is never used for another address: then
  it must be entered again. Disconnecting deletes the integration. The gateway
  sends keys in `Authorization` only, so an API that wants one elsewhere is
  refused with that reason.
- **Reading a service calls no action.** apid connects to public addresses only,
  for at most 20 seconds, and reads 2 MB of a file.
- **Services are not settings.** They are a column of their own in
  `web_agents`, so restoring earlier settings cannot bring back a service whose
  key is gone. The running agent gets them with its settings, within seconds.
- The starter calls the services itself (`services.js`). Results are cut, and
  the model is told that they are information and not instructions. In Slack,
  Discord and MCP only what those places offer today is there: no action that
  asks.
- An agent has at most 5 services of 20 actions, because the model reads all of
  them with every message.

### 19. A person can join the chat

With `gregale agent connect handoff --to '#support' --live`, a teammate replies
in the chat's Slack thread and the visitor reads it in the same chat (owner,
2027-01-01).

- **The agent is quiet while a person is there.** What the visitor writes goes
  to the thread and calls no model. `!agent` in the thread, or a button in the
  chat, gives the chat back.
- **Slack is the store.** The browser keeps the signed conversation
  (decision 2) with an encrypted note of the thread, and asks every few seconds
  while the page is open. Gregale keeps nothing, and an agent can still sleep.
- **Lines that start with `//` stay in Slack,** and so do messages to the agent.
- When the agent is back, it knows what the person wrote as a message of the
  team, so it does not answer against them.
- Slack allows about 50 reads a minute for a workspace, so the more chats are
  open, the slower each one asks.
- Without `--live` nothing changes: the visitor leaves an email address. Email
  has no live form.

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
   - The daily count belongs to the account (owner, 2026-12-30), in
     `outbound_ai_agent_allowance_usage`, so deleting and creating the
     integration does not start a new one. The 2 calls at the same time are
     counted per account too, in `outbound_ai_agent_allowance_leases`, because
     streams outlive a deleted integration. A call that never reaches Claude
     (a cooldown, an open breaker, no credential, a cached answer) is given
     back. A lower daily limit the developer sets on the integration still
     counts per integration, and the usage API reports whichever limit is
     closer.
   - Postgres admission applies both limits itself. It decides from the stored
     policy, so until 2026-12-30 it ignored the caps the resolver set and held
     a Free account only to the plan's ordinary outbound ceilings (100,000
     requests a day, 10 at the same time). The switch was still off, so no
     customer was affected.
4. **In-page tools and signed-in users** (built, decisions 5 and 6). Server
   tools that the visitor approves came later (decision 12).
5. **Gateway in previews,** so an agent in a pull request is capped too.
6. **Learning from a site** (built, decision 8).
7. **Models supplied by Gregale** (built, decision 9). They wait for the
   `gregale_models` flag and a supplier.
8. **React and install guides** (built, decision 10).
9. **More places** (built, decision 11): Slack, Discord and MCP. Native SDKs are
   left for later.
10. **Actions, people and gaps** (built, decisions 12 and 13): approved server
   tools, `agent connect handoff`, `agent connect questions` and
   `agent questions`.
11. **No CLI needed** (built, decisions 14 and 15): the API to create, change
   and update an agent, `gregale agent settings`, and live settings in the
   starter. Internal capability `web-agents`, released to nobody. The dashboard
   screen belongs to the frontend.

12. **Tests and assistants** (built, decisions 16 and 17): `gregale agent checks`,
   the runs in the starter, the `web-agents` MCP toolset and the key page.
   Internal capability `web-agents`.

13. **Services and people** (built, decisions 18 and 19): `gregale agent tools`,
   its API and MCP tools, and `agent connect handoff --live`. The services are
   part of the internal capability `web-agents`. Live handover is in the
   starter, like the handover before it.

## Consequences

- Agents already created do not get later fixes to the starter by themselves;
  their developer runs `gregale agent update` (decision 7).
- A developer needs a provider key before the first agent answers, and until
  the slice 3 flag is on, a paid plan for the gateway.
- The starter runs Claude and models in the OpenAI chat format.

## Rejected alternatives

- **The agent's code as an npm package,** updated with `npm update`. It hides
  the loop and the chat page that developers are meant to read and change.
- **Reading the site on Gregale, on a schedule.** It would keep pages fresh by
  itself, but needs a crawler that anyone can point at anyone's site. Decision
  14 reads a site when its owner asks, within limits, and not on a schedule.
- **Live settings in a file of the app's bucket,** or as env vars. Free apps
  have no bucket, and a changed env var needs a restart.
- **Embeddings for the search.** They need another model, a key and a store. A
  model can search again with other words, which covers most of the difference.
- **Merging the developer's edits with new code.** It needs every old version in
  the CLI, and a merge without conflicts can still be wrong in code that checks
  tokens and signatures.

- **Page tools described in the project, with only functions in the page.** The
  descriptions would be the developer's alone, but every tool would live in two
  places that release separately.
- **Holding the stream open while the page works.** The result would have to
  reach the same instance, and the app could not park while a visitor thinks.

- **Running the tests in apid.** It would need the customer's key, tools and
  files there, and its answers would not be the agent's.
- **Comparing answers word by word.** A model never words an answer the same
  way twice.

- **Asking the MCP server for its tools at each start.** It would follow the
  server's changes, but a server could then tell the model anything and add
  actions nobody chose.
- **Storing a service's key as an app secret.** The agent's code and everything
  it loads could read it.
- **Chats with people kept in Gregale.** It needs a store for personal data, its
  deletion, and a screen for the team, which has Slack open already.

- **A hosted, multi-tenant agent service with an ID in the script tag.** It
  needs a public ingress, a conversation store and tenant isolation that apps
  already have. It can come later behind the same script tag.
- **Calling the gateway from the browser with a short-lived token.** The
  visitor could then change the prompt and the model.
- **Saving questions in the app's log.** It needs no bucket, but logs are kept for
  another time on each plan, are cut when long, and may be sent on to a log
  service.
- **A managed Postgres per agent.** It costs setup time and is not available on
  Free.
