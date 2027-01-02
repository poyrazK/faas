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
`inputs`, `checkout`, `input_untrusted`, `ai_budget_millicents` and `dedupe_key`. They hold for the whole
conversation. The agent version is fixed when it starts, so a new release does
not change an agent halfway; you can [move it](#move-to-another-agent-version) yourself. Send a `dedupe_key` to make a retry safe: the
same key returns the first message.

One turn runs at a time. A message sent while the agent works waits its turn.

## Edit the last message or ask again

`replaces` puts a message in the place of the user's last one. Give the `seq` of that
message:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-conversations/$ID/messages \
  -d '{"replaces": 3, "content": "I meant the web app."}'
```

Without `content` the same text is sent again. The message keeps its files, unless you
name others in `files`; an empty list sends none.

The agent forgets the turn it had for the old message: the new turn starts from the
files and messages before it. An agent with memory also forgets what it first learned in
the old turn, and knows again what that replaced. A fact that a person accepted or edited
stays. What its tools did elsewhere, such as a sent email, stays done.

- Only the last message can be replaced, and only while the agent does not work. Otherwise
  the answer is `agent_message_not_last` or `agent_conversation_busy`.
- The new message has its own `seq` and says in `replaces` which one it stands for. Remove
  the messages from that `seq` on, and the replies to them, from what you show. The
  message list leaves them out.
- The new turn costs like any other, and what the old one cost stays on the bill and in
  the conversation's budget.
- When the files before the last turn are gone, the new turn starts from the messages
  alone.

From a terminal, use `gregale agent conversation retry <id>`, with a message to change it.

## Move to another agent version

```bash
curl -X PATCH -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-conversations/$ID -d '{"agent_version": 0}'
```

`0` is the version that a new conversation gets now; you can also name one. While a new
version rolls out step by step, `0` keeps the conversation on the version it has if that is
the old or the new one, and moves it to the old one otherwise. Name the number to move it to
the new version before the rollout ends.

A turn that runs keeps its version, and the next one uses the new one. It has the files and
the messages so far, but starts a new session of the harness, so that the new instructions
apply. From a terminal: `gregale agent conversation move <id> latest`.

## Send files

Upload each file to the conversation, then name it in a message:

```bash
FILE=$(curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" --data-binary @error.log \
  "https://api.gregale.dev/v1/agent-conversations/$ID/files?name=error.log" | jq -r .id)

curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-conversations/$ID/messages \
  -d "{\"content\": \"What went wrong here?\", \"files\": [\"$FILE\"]}"
```

The body of the upload is the file itself. To send files with the first message, start
the conversation without one. From a terminal, `start` and `send` take `--file`.

The agent finds the files in `/input/files/<seq>/`, where `seq` is the number of the
message, and its prompt names them. Later turns get them too: the newest ones first, up
to 10 MiB together.

A file can say anything, so a message with files makes the conversation
[tainted](agent-run-tools.md#after-a-run-reads-outside-content), like a message from a
web page. Send a file within an hour of its upload; after that
it is deleted.

## Get files from the agent

A reply lists the files the agent wrote to `output/` in `files`, and a message lists what
was sent with it. Read either by name:

```bash
curl -OJ -H "Authorization: Bearer $GREGALE_TOKEN" \
  https://api.gregale.dev/v1/agent-conversations/$ID/messages/2/files/report.csv
```

`gregale agent conversation file get <id> <seq> <name>` does the same.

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

## Get a webhook when a message ends

Your backend can wait for a signed webhook instead of a stream. Add an account webhook
that names the events, with a key that can manage account webhooks:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/account/release-webhooks \
  -d '{"target_url": "https://app.example.com/gregale", "webhook_secret": "'"$SECRET"'",
       "event_filter": ["agent_conversation.replied", "agent_conversation.message_failed", "agent_run.approval_requested"]}'
```

| Event | When |
|---|---|
| `agent_conversation.replied` | The agent answered or asked a [question](#when-the-agent-asks-a-question) |
| `agent_conversation.message_failed` | No answer comes: the turn failed, the message was stopped, or its turn never started |
| `agent_run.approval_requested` | A call [waits for your approval](#approve-a-call-in-the-conversation). It has the `conversation_id` |

```json
{"conversation_id": "CONVERSATION_ID", "agent": "support", "agent_id": "AGENT_ID", "message_seq": 1,
 "message": {"seq": 2, "role": "assistant", "state": "done", "content": "I found two apps.",
             "reply_to": 1, "run_id": "RUN_ID", "created_at": "2026-12-29T12:00:00Z"}}
```

`message_seq` is the message the user sent. `message` is the reply as the message list
shows it, with its `question`, `files` and `error`. When no turn ran, there is no reply,
and `message` is the user's own, with the reason in `error`. A stopped message has the
state `cancelled`.

- Every message ends in exactly one of the first two events. The same delivery can arrive
  twice, so [verify the signature](webhook-receiver-verification.md) and ignore a delivery
  ID you have seen.
- Events can arrive out of order. Sort by `message_seq`.
- An agent whose version has deliveries sends the event once they have ended.
- The event has the whole reply. Your receiver gets what users and the agent say, so
  treat its logs like the conversation.
- A deleted conversation sends no more events. What was said in it is removed from the
  delivery log and the failed events at once.
- A message that still waits when its conversation expires fails with
  `conversation_expired`. An event not sent by then arrives without the text.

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

## Limit what a conversation costs

`ai_budget_millicents` limits what the model calls of all turns cost together. 100,000
is one US dollar. Set it when you start the conversation, or change it later; `0` removes
it:

```bash
curl -X PATCH -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agent-conversations/$ID \
  -d '{"ai_budget_millicents": 200000}'
```

A turn whose next model call does not fit what is left fails with `budget_exhausted`, so
a little of the limit can stay unspent. After that a new message is
refused with `agent_conversation_budget_reached`, and one that was waiting fails with
`conversation_budget_reached`. `ai_spent_millicents` shows what the turns have cost. The
agent's own budget still applies to each turn, and compute is not part of this limit.

From a terminal, use `start --budget 2` and `budget <id> 2`.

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
| `POST /v1/agent-chat/messages` | Send a message, or replace the last one with `replaces` |
| `GET /v1/agent-chat/stream` | Follow it live |
| `POST /v1/agent-chat/stop` | Stop the agent |
| `POST /v1/agent-chat/files?name=` | Upload a file, with a token made with `"files": true` |
| `GET /v1/agent-chat/messages/{seq}/files/{name}` | Read a file, with such a token |

```js
const res = await fetch("https://api.gregale.dev/v1/agent-chat/stream", {
  headers: { Authorization: `Bearer ${token}` },
});
```

Use `fetch` for the stream, because `EventSource` cannot send the header.

`gregale init --template agent-chat-node` gives you a working chat page: a small
server that makes the tokens, and a client that follows the stream, reconnects,
shows drafts and what the agent does, turns choices into buttons, and lets the visitor
edit the last message or try it again. `gregale agent conversation token create` makes a token by hand.

- Anyone who has the token can read the whole conversation and send its remaining
  messages. `allowed_origins` stops other sites in a browser, not a copied token
  outside one. Give each visitor a conversation of their own.
- Messages sent with a token are untrusted: from the first one, the agent's
  [sensitive tools](agent-run-tools.md#after-a-run-reads-outside-content) wait
  for your approval.
- Pages see no run IDs, no agent, tool or call names and no error details. An `activity`
  event has only its `kind`.
- A page can send and read files only when its token was made with `files`. It gets no
  files of a turn that failed.
- Each message starts a run that you pay for. Limit it with `max_messages`, the
  conversation's `ai_budget_millicents`, the agent's model budget and its timeout. A conversation takes at most 10 messages
  a minute from pages.
- `DELETE /v1/agent-conversations/{id}/tokens` ends every token of a conversation.
  Open streams close within seconds.

## Stop, delete and expiry

`POST /v1/agent-conversations/{id}/stop` cancels the running turn and the messages
that wait. The conversation goes on with the next message.

A conversation is kept for 30 days after its last message.
`DELETE /v1/agent-conversations/{id}` ends it sooner. Both delete its messages and files,
and its runs' prompts, inputs, outputs, files, logs and timelines, and take what was said
out of the webhook delivery log. The runs' usage
stays for your bill. `DELETE` also removes what an agent with memory first learned in
the conversation; expiry keeps those facts.

## What the agent remembers

The next turn gets the files of the last one: the working directory, `output/`
and the checkout. A preset harness with its own command also resumes its own
session. Installed system packages and running processes are lost.

A reply does not wait for the turn's files to be stored. A message sent in the moment
after it does.

Files are kept for the newest two turns, and for as many conversations as your plan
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
| Stored files users sent (`AgentConversationFileBytesPerAccount`) | 0 | 1 GiB | 10 GiB | 50 GiB |

| Per conversation | |
|---|---|
| Messages and replies | 2,000 |
| Messages that wait | 10 |
| Size of a message | 32 KiB |
| Files of a message | 5, and 10 MiB together |
| Files users sent | 200, and 200 MiB together |
| Uploaded files not sent yet | 10, and 20 MiB together |
| Files uploaded from pages | 20 a minute |
| Size of a question | 2,000 bytes, and 200 for a choice |
| Live tokens | 20 |
| Lifetime of a token | 1 minute to 24 hours, 1 hour by default |
| Messages of a token | 1 to 500, 50 by default |
| Streams of a token | 3 |

Each turn also counts against your plan's agent runs, at once and per day. At a
limit, or at your account's monthly spend cap, a new message is refused, and one
that was waiting fails with the reason.
