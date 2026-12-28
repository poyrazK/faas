# Talk with a hosted agent

A conversation is a series of messages with one hosted agent. Each message is
one turn: the agent runs in a fresh microVM, continues where the last turn
ended, and its answer is saved as a reply. You can send messages from your
backend, and let a web page talk in one conversation with a short-lived token.

## Try it from your terminal

```bash
gregale agent conversation start support "My deploy fails. Can you look?"
gregale agent conversation send <conversation-id> "It is the api app."
```

Both wait for the reply and show it while the agent writes it. `watch` follows a
conversation, `message list` shows all of it, and `stop` and `delete` end it.

## Start one and send messages

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agents/support/conversations \
  -d '{"message": {"content": "My deploy fails. Can you look?"}}'
```

The response holds the conversation's `id`. Send the next message to it:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-conversations/$ID/messages \
  -d '{"content": "It is the api app.", "dedupe_key": "msg-2"}'
```

Every field of the first request is optional: `message`, `version`, `tenant`,
`inputs`, `checkout`, `input_untrusted` and `dedupe_key`. They hold for the whole
conversation. The agent version is fixed when it starts, so a new release does
not change an agent halfway. Send a `dedupe_key` to make a retry safe: the
same key returns the first message.

One turn runs at a time. A message sent while the agent works waits its turn.

## Read the replies

`GET /v1/agent-conversations/{id}/messages` lists messages and replies, oldest
first. Continue with `after` set to `next_after`. A message's `state` is `queued`,
`working`, `done`, `failed` or `cancelled`. A reply names the message it answers in
`reply_to`, and has an `error` when its turn failed.

The reply is, in order:

1. the string `reply` in the `result.json` the agent writes to `output/`;
2. the final answer that Claude Code prints as JSON;
3. what the agent printed to standard output.

Known key formats and values with secret names are replaced before a reply is
saved. A reply over 64 KiB keeps its end and is marked `truncated`.

## Follow it live

```bash
curl -N -H "Authorization: Bearer $GREGALE_TOKEN" \
  https://api.gregale.dev/v1/agent-conversations/$ID/stream
```

| Event | Data |
|---|---|
| `message` | A message or a saved reply. Its `seq` is the event ID |
| `state` | `idle` or `working`, and how many messages wait. `waiting_for` is `approval` while the turn waits for one |
| `draft` | What the agent is writing. Add `text` to what you have, or start over when `reset` is true |
| `activity` | The tool the agent asked for last, and its `kind`: `reading_files`, `editing_files`, `running_commands`, `browsing`, `planning` or `using_tool`. An empty `kind` means it uses none now |
| `approvals` | Every call that waits for your approval now. An empty list when none does |

A draft is a preview, and the saved reply replaces it. Agents make several model
calls in one turn, so a draft can start over. Each stream starts with the current
`state`, `activity` and `approvals`. A stream closes after 5 minutes.
Reconnect with the last `message` event's ID in `Last-Event-ID` and no message is
missed.

## Approve a call in the conversation

A call to a tool in [approve mode](agent-run-tools.md#approve-a-call) holds the turn
until you decide. `gregale agent conversation start` and `send` show the call and ask
you when you are at a terminal; `watch` prints the commands that decide it. Your backend
gets the call in the `approvals` event, and decides it with the run's own route:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-runs/$RUN_ID/approvals/$APPROVAL_ID \
  -d '{"decision": "approve"}'
```

A web page learns only that the turn waits, in `waiting_for`. It never sees the call and
cannot approve it.

## When the agent asks a question

In a conversation the agent has the tool `gregale_ask_user`. It asks one question, with
2 to 6 choices or none, and ends its turn. The reply then has a `question`:

```json
{"seq": 2, "role": "assistant", "state": "done", "content": "I found two apps.", "reply_to": 1,
 "question": {"text": "Which one do you mean?", "choices": ["api", "worker"]}}
```

The next message is the answer: send the text of a choice, or anything else. Nothing runs
while you wait, so an answer can take days. An agent with a command of its own can write
the same `question` next to `reply` in its `result.json`. A turn that failed asks nothing.

## Let a web page talk

Never put your API key in a page. Ask for a token for one conversation in your
backend, and give that to the page:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-conversations/$ID/tokens \
  -d '{"allowed_origins": ["https://app.example.com"], "ttl_seconds": 3600, "max_messages": 50}'
```

The token is shown once. The page sends it to these paths, which need no
conversation ID:

| Request | Does |
|---|---|
| `GET /v1/agent-chat` | State, and how many messages the token has left |
| `GET /v1/agent-chat/messages` | Messages and replies |
| `POST /v1/agent-chat/messages` | Send a message |
| `GET /v1/agent-chat/stream` | Follow it live |
| `POST /v1/agent-chat/stop` | Stop the agent |

```js
const res = await fetch("https://api.gregale.dev/v1/agent-chat/stream", {
  headers: { Authorization: `Bearer ${token}` },
});
```

Use `fetch` for the stream, because `EventSource` cannot send the header.

`gregale init --template agent-chat-node` gives you a working chat page: a small
server that makes the tokens, and a client that follows the stream, reconnects,
shows drafts and what the agent does, and turns choices into buttons. `gregale agent conversation token create` makes a token by hand.

- Anyone who has the token can read the whole conversation and send its remaining
  messages. `allowed_origins` stops other sites in a browser, not a copied token
  outside one. Give each visitor a conversation of their own.
- Messages sent with a token are untrusted: from the first one, the agent's
  [sensitive tools](agent-run-tools.md#after-a-run-reads-outside-content) wait
  for your approval.
- Pages see no run IDs, no agent, tool or call names and no error details. An `activity`
  event has only its `kind`.
- Each message starts a run that you pay for. Limit it with `max_messages`, the
  agent's model budget and its timeout. A conversation takes at most 10 messages
  a minute from pages.
- `DELETE /v1/agent-conversations/{id}/tokens` ends every token of a conversation.
  Open streams close within seconds.

## Stop, delete and expiry

`POST /v1/agent-conversations/{id}/stop` cancels the running turn and the messages
that wait. The conversation goes on with the next message.

A conversation is kept for 30 days after its last message.
`DELETE /v1/agent-conversations/{id}` ends it sooner. Both delete its messages,
and its runs' prompts, inputs, outputs, files, logs and timelines. The runs' usage
stays for your bill. `DELETE` also removes what an agent with memory first learned in
the conversation; expiry keeps those facts.

## What the agent remembers

The next turn gets the files of the last one: the working directory, `output/`
and the checkout. A preset harness with its own command also resumes its own
session. Installed system packages and running processes are lost.

Files are kept for the newest turn only, and for as many conversations as your plan
allows; the longest idle ones lose theirs first. Such a conversation goes on from
its messages: up to 24 KiB of the latest ones are put before the new one. The same
happens after a turn whose machine failed, and with an image or a command of your
own: it gets the earlier messages as JSON lines, then the new one.

If any turn read untrusted content, every later turn starts
[tainted](agent-run-tools.md#after-a-run-reads-outside-content).

## Limits

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Open conversations (`AgentConversationsPerAccount`) | 0 | 100 | 1,000 | 10,000 |
| Conversations that keep files (`AgentConversationWorkspacesKept`) | 0 | 20 | 200 | 1,000 |
| Streams open at once (`AgentConversationStreamsPerAccount`) | 0 | 25 | 100 | 300 |

| Per conversation | |
|---|---|
| Messages and replies | 2,000 |
| Messages that wait | 10 |
| Size of a message | 32 KiB |
| Size of a question | 2,000 bytes, and 200 for a choice |
| Live tokens | 20 |
| Lifetime of a token | 1 minute to 24 hours, 1 hour by default |
| Messages of a token | 1 to 500, 50 by default |
| Streams of a token | 3 |

Each turn also counts against your plan's agent runs, at once and per day. At a
limit, or at your account's monthly spend cap, a new message is refused, and one
that was waiting fails with the reason.
