# agent-chat-node

A chat page for a hosted agent: replies appear while the agent writes them,
the page says what the agent is doing, the agent can ask questions with
buttons to answer, the visitor can edit the last message or try it again, files
go both ways if you allow it, and each visitor has one conversation that survives a reload.

This starter is a preview. Your account needs agents and agent conversations.

## How it works

1. Your server signs the visitor in, starts a conversation, and gives the page
   a short-lived token for it.
2. The page talks to Gregale with that token: it sends, follows and stops. Your
   API key stays on the server.

| File | |
|---|---|
| `server.js` | Sign-in, the visitor's conversation, and its token |
| `gregale.js` | The three API calls the server makes |
| `public/chat.js` | Follows a conversation. It has no page code, so you can use it with any framework |
| `public/page.js`, `index.html`, `chat.css` | The page |
| `agent.json` | The agent. Change the prompt to your task |

## Set up

```sh
# 1. The agent. Put the ID of your Anthropic integration in agent.json first.
curl -fsS -X POST https://api.gregale.dev/v1/agents \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "content-type: application/json" -d @agent.json

# 2. Try it from your terminal.
gregale agent conversation start support "Hello, who are you?"

# 3. This site.
gregale deploy --template agent-chat-node --name <slug> --no-require-authn
gregale env set --app <slug> CHAT_API_KEY=<key with deploy:write> \
  DEMO_PASSWORD=<a long random password> --restart
```

Open the site and sign in with any name and your demo password.

## Before real visitors use it

- Replace `visitorOf` in `server.js` with your own login. It decides whose
  conversation the browser gets.
- Every message starts an agent run that you pay for. A token sends at most 50
  messages, and the page can get another. Count messages per visitor in your
  own database, set `CONVERSATION_BUDGET_USD`, and set `ai_budget_millicents` in
  `agent.json`: it is what one message may spend on models.
- A visitor who may use files can download everything the agent writes to
  `output/`. Let the agent write nothing there that a visitor must not see.
- What visitors write is untrusted. The agent's sensitive tools wait for your
  approval: the page says so, and `gregale agent conversation watch <id>` or
  the `agent_run.approval_requested` webhook tells you. A visitor never
  approves.
- The page shows the agent's text as text. If you render Markdown, sanitize it.

## Settings

| Setting | |
|---|---|
| `CHAT_API_KEY` | A Gregale API key with `deploy:write`. Replacing it starts new conversations |
| `DEMO_PASSWORD` | Password of the demo sign-in; nobody can sign in without it |
| `AGENT` | Name of the agent; `support` by default |
| `CHAT_FILES` | `1` lets visitors send files and download those of their conversation. Your account needs files in conversations |
| `CONVERSATION_BUDGET_USD` | What the model calls of one conversation may cost together in US dollars, such as `2`. No limit by default. The site does not start with a value that is no amount |
| `PUBLIC_URL` | The page's address, if a proxy in front of the app changes the host |
| `GREGALE_API_URL` | The Gregale API; defaults to `https://api.gregale.dev` |

## Test

```sh
npm test
```
