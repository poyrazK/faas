# Deploy an AI agent API

An AI agent behind an HTTP API is an ordinary web app on Gregale: a server
that receives a request, runs the agent loop (call the model, run the tools
it asks for, call it again) and returns or streams the answer. This page
covers what is different about agents: secrets, long requests, streaming,
cost, and work that outlives a request. The example is a FastAPI app on the
Anthropic Python SDK; the same points apply to any framework or model
provider. What every app shares is on [Deploy a web framework](frameworks.md).

An agent spends most of its life waiting for users. Gregale bills an app only
while it handles requests and parks it in between, so an idle agent costs
nothing to keep deployed; model tokens are billed by the model provider per
request.

To add a chat to a website without writing the server, start from
[Put an agent on your website](#put-an-agent-on-your-website).

## Put an agent on your website

One command gives you an agent with a chat page, a script tag for your site and
limits for anonymous visitors. It needs an Anthropic key and no database. Free
runs one agent, with up to 1,000 model calls a day and 2 at the same time, as
this becomes available to your account; Hobby, Pro and Scale run more:

```bash
export ANTHROPIC_API_KEY=sk-ant-...
gregale agent create support --site https://www.example.com
```

It writes the agent to `./support`, reads the public pages of your site so the
agent can answer from them, deploys it as a public app, and prints its URL and
the line to add to your pages:

```html
<script src="https://<your-app-url>/agent.js" data-label="Ask us" defer></script>
```

[Add your agent to a website or app](add-agent-to-site.md) says where the line goes
in WordPress, Shopify, Webflow, Framer, Squarespace and Wix, and covers React,
Next.js, desktop and mobile apps.

Then make it yours: write its instructions in `agent.md`, put what it should
know in `knowledge/`, add functions in `tools.js`, and run
`gregale deploy --rollout immediate` in that directory. Without the flag, an
update on a paid plan reaches visitors gradually. `--prompt` sets the
instructions from the start. To allow another site, add it to
`allowed_origins` in `agent.json` and deploy.

**Let it learn your site.** The pages are read from your machine, without a
model, and saved as text in `knowledge/site/`. The agent searches them when a
visitor asks, so a large site does not make each message cost more. In the
agent's directory:

```bash
gregale agent knowledge import                            # refresh the pages
gregale agent knowledge import https://help.example.com   # add another site
gregale deploy --rollout immediate
```

A refresh keeps pages you edited or deleted, and removes pages that are gone from
the site. It reads up to 100 pages (`--max-pages` raises that to 1,000), obeys
`robots.txt`, and cannot read pages behind a sign-in or drawn with JavaScript.
Look the pages over before you deploy: the agent can repeat all of them. To
start without your site, pass `--no-learn`.

**Let it act on your site.** Give the agent functions of your page. They run in
the visitor's browser with the visitor's own session, and the chat asks the
visitor before each one, unless you mark it `readOnly`:

```html
<script>
  (window.gregaleAgent ||= []).push((agent) => {
    agent.tool("add_to_cart", {
      description: "Add a product to the visitor's cart.",
      input: { sku: "The product's SKU" },
    }, ({ sku }) => cart.add(sku));
  });
</script>
```

**Tell it who is signed in.** A short-lived token from your backend names the
user, and your tools in `tools.js` can then look up that person's own records.
The README in your agent's directory covers both.

**Use it in other places.** The same agent, with the same knowledge and caps,
answers in Slack and Discord, and gives Claude, ChatGPT, Cursor and other AI
apps what it knows ([how each one works](add-agent-to-site.md#slack)):

```bash
gregale agent connect slack
gregale agent connect discord
gregale agent connect mcp
```

**Keep it up to date.** New CLI versions bring a newer agent. In the agent's
directory:

```bash
gregale agent update --dry-run   # what would change
gregale agent update
gregale deploy --rollout immediate
```

Your instructions, knowledge, settings and tools stay as they are. If you
edited the agent's own code, the command changes nothing and names the files;
`--replace-changed` replaces them and keeps your versions beside them.

**What it can cost you.** The key goes to the [AI gateway](ai-gateway.md), not
into the app, and the agent stops at $5 a day in all and 200,000 tokens a day
per visitor. Set your own with `--daily-cost` and `--visitor-daily-tokens`, or
later:

```bash
gregale ai policy <integration-id> --daily-cost 25 --user-daily-tokens 100000
gregale ai users <integration-id>    # who used how much today
gregale ai traces <integration-id>   # one line per answer, with its cost and tool calls
```

**No provider key.** As models supplied by Gregale become available to your
account, a paid plan can run the agent on one of them, without an account
elsewhere. Calls are paid from your plan's allowance and your credit:

```bash
gregale ai model list
gregale agent create support --site https://www.example.com --model <model>
```

All your apps share one connection to these models, so the agent gets a daily
token cap of its own, worth `--daily-cost` at most. `gregale ai app-limit set`
changes it.

If the command stops halfway, run it again: it continues where it stopped. To
set up the steps yourself, start from `gregale init --template web-agent` and
follow its README.

The rest of this page covers an agent API you write yourself.

## Prepare the app

- **A health path that never calls the model.** Health checks run often;
  they shouldn't cost tokens. Add `/healthz` and point `hosting.health` at it.
- **Create the model client on first use,** not at import, so the app starts
  and answers `/healthz` even before its API key is set.
- **Put a token in front of the model.** Every request to the agent costs
  model tokens, so a public URL without authentication is an open bill.
  Check a bearer token in the app, or keep the app private and call it with
  a Gregale API key (see [Quickstart](quickstart.md)).
- **Validate tool input.** Tool arguments come from the model; check them
  before acting on them, and return an error result instead of raising.

A FastAPI app with a `Procfile` deploys from source with no `Dockerfile`:

```text
# Procfile
web: uvicorn app.main:app --host 0.0.0.0 --port $PORT
```

```yaml
# gregale.yaml
access: public     # the app checks its own bearer token
hosting:
  health: /healthz
```

## Set the secrets

Reserve the app, then set the model key and the caller token as secrets
before the first deploy:

```bash
gregale deploy --create-only --name my-agent
gregale env set --app my-agent ANTHROPIC_API_KEY=sk-ant-...
gregale env set --app my-agent AGENT_TOKEN="$(openssl rand -hex 24)"
gregale deploy --name my-agent
```

They arrive as environment variables and are sealed at rest; see
[Secrets](secrets.md). Never put a key in the repository or the image.

## Long requests and streaming

An agent can call the model several times before it answers. Gregale
requires an app to start its response within 30 seconds unless you raise
the app's request timeout, up to your plan's maximum (30 seconds on Free,
1 minute on Hobby, 5 on Pro, 15 on Scale; see [Plans and pricing](plans.md)):

```bash
gregale app update my-agent --request-timeout 300
```

Streaming avoids the wait: send events as the agent works, with
Server-Sent Events, and the response starts at once. With FastAPI:

```python
@app.post("/v1/ask/stream")
async def ask_stream(body: Ask):
    async def events():
        async for event in agent.run(conversation(body)):
            yield f"event: {event['type']}\ndata: {json.dumps(event)}\n\n"
    return StreamingResponse(events(), media_type="text/event-stream")
```

An open stream is a running request, so the instance stays up, and is
billed, until the stream ends. Cap the loop (for example at 8 model calls) so
one request can't run up a large bill.

## Work that outlives a request

For agent runs that take many minutes, wait for a person, or must not repeat
a tool after a crash, run the agent in a workflow with `runAgent`
(`run_agent` in Python): each model call and tool call is a durable step, and
a tool can wait for approval. See
[Run an AI agent](code-workflows-agents.md#run-an-ai-agent). For research jobs or
batches, start the work as a [job](jobs.md) and return its ID, then let the
caller poll for the result or receive it by webhook. Scheduled
agents run as [cron jobs](crons.md). Anything left running in the background
after a response stops when the app is parked.

## Keep state outside the app

The filesystem is ephemeral and an app can run as several instances, so
conversation history can't live in memory between requests. Either have the
caller send the history with each request (the example does this), or store
it in [managed PostgreSQL](postgres.md) keyed by a conversation ID.

## Cost controls

- Cap the agent's model calls per request, and its output tokens.
- Use a low thinking effort for short answers; raise it only where answers
  need it.
- Set a spend cap on your Gregale account ([Cost controls](cost-controls.md))
  and a spending limit with your model provider.
- Rate-limit callers at Gregale's edge before requests reach the app; see
  [Edge rules](edge-rules.md).

## Example repository

[gregale-dev/ai-agent-api](https://github.com/gregale-dev/ai-agent-api) is a
support agent on Claude: a tool-calling loop with a FAQ search tool, JSON
and Server-Sent Events endpoints, a bearer token in front of the model, and
validated tool input. It has no database, so it runs on every plan:

```bash
git clone https://github.com/gregale-dev/ai-agent-api
cd ai-agent-api
gregale deploy --create-only --name my-agent
gregale env set --app my-agent ANTHROPIC_API_KEY=sk-ant-...
gregale env set --app my-agent AGENT_TOKEN="$(openssl rand -hex 24)"
gregale deploy --name my-agent
```

For a remote MCP server instead of an HTTP API, see
[Host an MCP server](mcp-hosting.md).
