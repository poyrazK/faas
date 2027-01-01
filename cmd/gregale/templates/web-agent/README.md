# web-agent

An AI agent you can put on a website, link to as a page, or open in a desktop
or mobile app's webview. It streams answers, remembers the conversation, runs
your tools, can act in the visitor's page, and limits anonymous visitors. It needs no database, and between
messages the app parks.

## Deploy

`gregale agent create <name>` does all of this section for you. Did it make this
directory? Then `gregale deploy` is all you need after a change.

To do it step by step, run these in this directory. Your model key goes to the Gregale AI gateway,
not into the app.

```sh
gregale deploy --create-only --name <slug>
ANTHROPIC_API_KEY=sk-ant-... gregale add ai --app <slug> --provider anthropic
(umask 077 && echo "AGENT_SECRET=$(openssl rand -hex 32)" > ../web-agent.secrets)
gregale deploy --name <slug> --secrets-file ../web-agent.secrets --no-require-authn
```

The app is public because visitors have no Gregale key. Before you share it,
set hard limits with the integration ID that `gregale add ai` printed:

```sh
gregale ai policy <integration-id> --daily-cost 5 --user-daily-tokens 200000
```

On Free, the AI gateway serves one agent, as it becomes available to your
account. Without the gateway, put `ANTHROPIC_API_KEY` in the secrets file and
set a spend limit at Anthropic: the app's own limits only slow a visitor down.

## Put it on your site

1. Add your site to `allowed_origins` in `agent.json` and deploy again:

   ```json
   "allowed_origins": ["https://www.example.com"]
   ```

2. Add one line to your pages, with your app's URL:

   ```html
   <script src="https://<your-app-url>/agent.js" data-label="Ask us" defer></script>
   ```

A site that is not in the list shows an empty frame. `http://localhost` always
works, so you can try it before you publish. If your site sends a
Content-Security-Policy, allow the app's URL in `script-src` and `frame-src`.
For WordPress, Shopify, Webflow, React and others, see
https://gregale.dev/docs/add-agent-to-site. `data-color` sets the button's color; `color` in `agent.json` sets the chat's.

Anywhere else, open the app's URL: it is a full chat page. In Electron, Tauri,
iOS or Android, load that URL in a webview.

## Let it learn your site

`gregale agent create --site` reads your public pages into `knowledge/site/`,
and the agent searches them when a visitor asks. After your site changes:

```sh
gregale agent knowledge import          # reads the same site again
gregale agent knowledge import https://help.example.com   # adds another one
gregale deploy --rollout immediate --no-require-authn
```

- It runs on your machine and uses no model. It reads 100 pages at most, unless
  you pass `--max-pages`, follows `robots.txt`, and cannot read pages that need
  a sign-in or JavaScript.
- Edit or delete any page: a refresh keeps your change. You can add your own
  files there too, for text that is too long for `knowledge/`.
- Look the pages over before you deploy. The agent can repeat all of them, and
  treats what they say as true.

## Let the agent act

Give the agent functions of your page. They run in the visitor's browser, with
the visitor's own session, so the agent can do only what the visitor can:

```html
<script>
  (window.gregaleAgent ||= []).push((agent) => {
    agent.tool("add_to_cart", {
      description: "Add a product to the visitor's cart.",
      title: "Add to cart",
      input: { sku: "The product's SKU", quantity: { type: "integer", minimum: 1 } },
    }, async ({ sku, quantity }) => {
      await cart.add(sku, quantity);
      return { items: cart.length };
    });
  });
</script>
```

- **The visitor approves each call.** The chat shows the title and the values,
  and nothing runs until they press Allow. Set `readOnly: true` for a function
  that changes nothing, such as reading the cart or opening a page; it runs
  without asking.
- `input` maps each field to a description or a JSON Schema, and every field is
  required. Pass `input_schema` to write the whole schema.
- What the function returns goes back to the agent. An error it throws does
  too, with its message.
- **Check the values,** as you would for a form. The model wrote them, and a
  visitor or a text it read may have steered it.
- A function may open another page. The chat opens again there and goes on.
- `agent.tool` returns a function that removes the tool, for a React effect.
  In React, `useAgentTool` from `@gregale/sdk-node/agent/react` does this.
  `agent.open()` and `agent.close()` open and close the chat, and
  `agent.show(false)` takes the button off the page.

The snippet works before or after the script tag.

## Know who is signed in

Your backend says who the visitor is with a short-lived token, so the agent can
answer "where is my order?" for that person only.

1. Make a secret, and set it on the agent and in your backend:

   ```sh
   export AGENT_USER_SECRET=$(openssl rand -hex 32)
   gregale env set --app <slug> AGENT_USER_SECRET="$AGENT_USER_SECRET" --restart
   ```

2. Add a route to your backend that returns a JWT for the signed-in user, or an
   empty answer. Any JWT library works; with `jsonwebtoken`:

   ```js
   app.get("/agent-token", (req, res) => {
     if (!req.user) return res.send("");
     res.send(jwt.sign({ name: req.user.name }, process.env.AGENT_USER_SECRET,
       { algorithm: "HS256", subject: String(req.user.id), expiresIn: "10m" }));
   });
   ```

3. Tell the chat, on every page:

   ```js
   (window.gregaleAgent ||= []).push((agent) =>
     agent.user(() => fetch("/agent-token").then((r) => r.text())));
   ```

Tools in `tools.js` then get `user.id`, `user.name` and `user.claims`, and a
tool with `signedIn: true` is offered to signed-in visitors only. The model sees
the name, never the ID or the other claims. Limits count per user instead of
per network address. The chat of a signed-in user is theirs alone: it is
cleared when someone else signs in or they sign out. If your site does that
without loading a page, call `agent.user(...)` again, with `null` to sign out.

## Use it in other places

The same agent, with the same knowledge, tools and caps:

```sh
gregale agent connect slack
gregale agent connect discord
gregale agent connect mcp
```

- **Slack.** The command prints a link that creates the Slack app with
  everything filled in, then asks for two values to copy from it. Mention the
  agent in a channel, or write to it directly. It reads the thread it is asked
  in, so a thread is one conversation.
- **Discord.** The command asks for your Discord app's bot token, adds `/ask` and
  forgets the token. Each `/ask` stands alone.
- **MCP.** Claude, ChatGPT, Cursor and other AI apps get an address,
  `https://<your-app-url>/mcp`, with the tools `search` and `fetch` for what the
  agent knows. They use their own model, never yours. **Anyone with the address
  can read all of `knowledge/`.** Give them a tool from `tools.js` with
  `public: true`. They call it directly, so check its input.

People there are anonymous to your site: tools with `signedIn: true` are not
offered, and neither are functions of your page. Limits count per person in
Slack and Discord, and per network address over MCP.

To disconnect, run `gregale env unset --app <slug> SLACK_BOT_TOKEN --restart`, or
the same with `DISCORD_PUBLIC_KEY`, or set `"mcp": false` in `agent.json` and
deploy.

## Connect a service without code

```sh
gregale agent tools inspect --mcp https://mcp.example.com/mcp
gregale agent tools connect calendar --mcp https://mcp.example.com/mcp --allow free_slots --allow book
```

It takes an MCP server or, with `--openapi`, an OpenAPI 3 file. Actions that may
change something ask the visitor first. The service's key stays in Gregale's
gateway; this app never has it. `--user-field customer_id=user.id` sets an input
from the signed-in visitor. Visitors get it without a deploy.

## Let the agent change things on your server

A tool in `tools.js` that books, cancels or refunds needs `approve: true`. The
chat shows its `title` and every value it was given, and the tool runs only
after the visitor presses **Allow**.

```js
{
  name: "cancel_order",
  title: "Cancel this order?",
  description: "Cancel one of the visitor's orders that has not shipped.",
  input_schema: { type: "object", properties: { order: { type: "string" } }, required: ["order"], additionalProperties: false },
  signedIn: true,
  approve: true,
  run: async ({ order }, { user, key }) => cancelOrder(order, { owner: user.id, idempotencyKey: key }),
}
```

- **Check that it is theirs.** Approval proves that the visitor said yes, not
  that the order belongs to them. Use `signedIn: true` and `user.id`.
- **Pass `key` on** as an idempotency key. A browser can send an approval twice,
  and the key is then the same.
- These tools work in the website's chat only. Slack, Discord and MCP have
  no button to approve with, so they are not offered there.

## Hand a chat over to a person

```sh
gregale agent connect handoff                  # to your account's email address
gregale agent connect handoff --to '#support'  # to a Slack channel
gregale agent connect handoff --to help@example.com --from agent@example.com
```

When the agent cannot help, or a visitor asks for a person, it asks for their
email address and shows what it will send. Once they allow it, your team gets
the chat, and answering an email goes straight to the visitor.

- Slack needs `gregale agent connect slack` first. Invite the agent to the
  channel, or it cannot post there.
- Email needs a plan with Gregale email. Another address than your account's
  own needs a sender on a domain you verified (`gregale email`).
- Your team gets at most 20 chats an hour (`handoffsPerHour`), 3 of them from one
  visitor (`handoffsPerVisitor`).
- The address is what the visitor typed. Do not treat it as proof of who they
  are.

With Slack, your team can also answer in the chat itself:

```sh
gregale agent connect handoff --to '#support' --live
```

- Replies in the thread appear in the visitor's chat, and the agent stays quiet.
  The visitor need not leave an email address.
- Write `!agent` in the thread to give the chat back. The visitor can also go
  back to the assistant.
- A line that starts with `//` stays in Slack.
- The visitor reads replies only while the page is open.

To stop, run `gregale env unset --app <slug> AGENT_HANDOFF_TO --restart`.

## See what it could not answer

```sh
gregale agent connect questions   # once
gregale agent questions
```

The first command makes the agent save what visitors ask in the chat, in a
private bucket of your app. The second lists the questions it could not
answer; `--all` shows the others and the answers too. Add what is missing to a
file in `knowledge/` and deploy.

- It is off until you turn it on. While it is on, the chat says that it is
  saved. Mention it in your privacy policy as well.
- A daily cron deletes everything before it is 30 days old.
- Visitors may write personal data into a chat, so treat the bucket as such.
  Chats in Slack and Discord, and calls over MCP, are not saved.
- Your own interface shows no such notice: show `notice` from `/config.json`.

To stop, run `gregale env unset --app <slug> AGENT_SAVE_QUESTIONS --restart`.
What was saved is still deleted on time, as long as the cron stays.

## Make it yours

| File | What it holds |
|---|---|
| `agent.md` | The agent's instructions |
| `knowledge/` | Markdown or text files sent with every message, up to 200 KB in all |
| `knowledge/site/` | Pages it searches when a visitor asks |
| `agent.json` | Name, greeting, color, model, limits and the sites that may show the chat |
| `tools.js` | Functions the agent can call on the server |
| `public/chat.css` | The look of the chat page |

To change a limit from `limits.js`, name it in `agent.json`:

```json
"limits": { "messagesPerMinute": 20 }
```

**Without a deploy.** `gregale agent settings set` changes the name, greeting,
color, instructions, model, sites and common answers of the running agent.
Visitors get them within seconds. They come before `agent.json` and `agent.md`;
`--clear` goes back to the files, and `gregale agent settings history` and
`restore` go back in time. Questions sent to the agent while Gregale cannot be
reached are answered with the settings it has.

**Try a change first.** Save questions your visitors ask, and let the agent
answer them with new settings before visitors get those:

```sh
gregale agent checks create "Do you ship abroad?" --expect "Yes, to all of Europe"
gregale agent checks run --instructions-file agent.md --publish
```

`--publish` gives visitors the settings if every test passes. The agent's model
answers and judges, so a run costs a few model calls per question and counts
toward the daily cap. Your tools without `signedIn` or `approve` do run. Needs a
paid plan.

**Updates.** `gregale agent update` brings the agent's code up to the newest
starter. It never touches `agent.json`, `agent.md` or `knowledge/`, and keeps
`tools.js`, `package.json` and `chat.css` once you have changed them. The other
files are the agent's code: change one, and updates ask you to move your change
over by hand.

Everything in `agent.md` and `knowledge/` can reach a visitor. Keep secrets
out, and give every tool in `tools.js` that changes something `approve: true`.

**Another model.** `model` in `agent.json` names a Claude model. A model that
Gregale supplies needs no key: `gregale ai model list` shows them, and
`gregale agent create <name> --path . --model <model>` switches this agent to
one. For OpenAI's own models, set `"provider": "openai"` and the model in
`agent.json`, and run `gregale add ai --app <slug> --provider openai`.

The model must have a price in the AI gateway, or a daily cost cap refuses its
calls with `outbound_ai_model_unpriced`. `gregale ai prices` shows and sets
prices.

## Build your own interface

`POST /v1/chat` takes `{"message": "...", "state": "..."}` from your backend or
app and streams Server-Sent Events:

| Event | Data |
|---|---|
| `text` | `{"text"}`: the next piece of the answer |
| `tool` | `{"name"}`: the agent is running a tool |
| `page_tools` | `{"state", "calls"}`: run or approve these tools, then continue (below) |
| `state` | `{"state"}`: keep this one if no `done` or `page_tools` follows; it knows what was done |
| `done` | `{"state"}`: send it back with the next message |
| `error` | `{"code", "message"}`: the message is safe to show |

Leave `state` out to start a conversation. It is the conversation itself,
signed by the app. It expires a day after the last message, and changing
`AGENT_SECRET` ends every open conversation. A web page on another site cannot
call this route; use the script tag, or call it from your backend.

Your client can have tools too, in a mobile or desktop app for example. Send
`tools` with the message, a list of `{"name", "description", "input_schema"}`.
When the agent wants one, the stream ends with `page_tools` and its `calls`, a
list of `{"id", "name", "input"}`. Ask the user, run them, and continue the
same answer with a second request:

```json
{"state": "...", "results": [{"id": "...", "content": "...", "is_error": false}]}
```

A call with `"approve": true` runs on the server. Show the person its `title` and
`input`, and answer with `{"id": "...", "approved": true}` only if they agree.
Anything else counts as no.

A backend that calls this route is one visitor to the app: all its users share
one address and one set of limits. Send `user_token` with each request, a token
as described above, to tell them apart.

## Limits to know

- A visitor is a network address, so people behind one office address share
  limits.
- The rate counters are in memory. They start over when the app parks, and
  each instance counts on its own. The AI gateway's caps always hold.
- Only text carries over between messages. The agent does not see the results
  of tools it ran for an earlier message.
- An answer that waits for the page cannot continue after a deploy that changed
  the agent. The visitor is asked to send the message again.
- A page can offer 20 tools. One message can take 6 model calls, page tools
  included.

## Test

```sh
npm test
```
