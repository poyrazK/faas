# web-agent

An AI agent you can put on a website, link to as a page, or open in a desktop
or mobile app's webview. It streams answers, remembers the conversation, runs
your tools and limits anonymous visitors. It needs no database, and between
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
`data-color` sets the button's color.

Anywhere else, open the app's URL: it is a full chat page. In Electron, Tauri,
iOS or Android, load that URL in a webview.

## Make it yours

| File | What it holds |
|---|---|
| `agent.md` | The agent's instructions |
| `knowledge/` | Markdown or text files it answers from, up to 200 KB in all |
| `agent.json` | Name, greeting, model and the sites that may show the chat |
| `tools.js` | Functions the agent can call |
| `limits.js` | Message, conversation and rate limits |
| `public/` | The chat page and the script tag |

Everything in `agent.md` and `knowledge/` can reach a visitor. Keep secrets
out, and keep tools read-only: visitors are anonymous.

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
| `done` | `{"state"}`: send it back with the next message |
| `error` | `{"code", "message"}`: the message is safe to show |

Leave `state` out to start a conversation. It is the conversation itself,
signed by the app. It expires a day after the last message, and changing
`AGENT_SECRET` ends every open conversation. A web page on another site cannot
call this route; use the script tag, or call it from your backend.

A backend that calls this route is one visitor to the app: all its users share
one address and one set of limits.

## Limits to know

- A visitor is a network address, so people behind one office address share
  limits.
- The rate counters are in memory. They start over when the app parks, and
  each instance counts on its own. The AI gateway's caps always hold.
- Only text carries over between messages. The agent does not see the results
  of tools it ran for an earlier message.

## Test

```sh
npm test
```
