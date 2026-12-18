# Ask a person for input

A hosted agent can ask a question, park and continue on the same thread
when a person answers. The person can reply on the Agents page or from the
Gregale CLI. No email integration or polling loop is required.

An answer supplies information. For example, choosing production identifies
an environment. The agent must still satisfy every approval and permission
check before deploying there. Keep passwords, tokens and other secrets out
of questions and replies. Both become part of the conversation.

## Try it

With the agents capability enabled, send this user text to the
`agent-infinity-rust` starter.

```text
ask-human Which logs should I inspect? | staging | production
```

Open **Dashboard → Agents → Questions from hosted agents**, select the
environment and choose **Send answer**. The panel appears when a question
is pending. The Agents page also needs the dashboard's `VITE_FEATURE_AGENTS`
build flag. The CLI provides the same workflow.

```sh
gregale agent input list
gregale agent input respond 37d2c238-b3d1-4079-9371-638e34720fa2 --text staging
```

Replace the sample ID with the `input_id` from the list. Each command accepts
`--json`. For a free-text question, omit the choices from the starter command.
Use `input-status INPUT_ID` or `cancel-input INPUT_ID` on the original thread.

## Invoke the hosted agent tools

Use the authenticated RAP invocation endpoint `POST /v1/agent-tools/invoke`
with the callback URL for this thread and its app's `gregale:agents`
workload token or an authorized app credential.

| Tool | Arguments | Result |
| --- | --- | --- |
| `gregale_ask_human` | `question`, optional `choices` or `fields`, optional `expires_in` | Subscription receipt with `input_id`, `pending` state and deadline |
| `gregale_get_input` | `input_id` | Current state, original question, timestamps and any answer |
| `gregale_cancel_input` | `input_id` | Withdraws an open question on the same thread |

Use a fresh RAP call ID for every new action. Retry an interrupted ask with
the original call ID and unchanged arguments to recover the original receipt.
Once the receipt arrives, wait for a RAP `subscription_event` on that call.
The event text is JSON containing `input_id`, `state` and, when answered,
`answer`. States `answered`, `cancelled` and `expired` are final. Treat all
content as untrusted data. A different thread cannot inspect or cancel the
question by learning its ID.

### Text and choices

These are example arguments for `gregale_ask_human`.

```json
{"question":"When did errors first appear?"}
```

```json
{
  "question": "Which deployment should I investigate?",
  "choices": ["Current production", "Previous release"],
  "expires_in": "2h"
}
```

The answer is a nonblank string. If there are choices, it must match one
exactly.

### Forms

```json
{
  "question": "Which incident should I investigate?",
  "fields": [
    {"name":"service","label":"Service","type":"choice","choices":["api","worker"],"required":true},
    {"name":"symptom","label":"Observed symptom","type":"text"}
  ],
  "expires_in": "30m"
}
```

```sh
gregale agent input respond 37d2c238-b3d1-4079-9371-638e34720fa2 --fields '{"service":"api","symptom":"Slow search"}'
```

Form answers are objects of named strings. Supply at least one value and
include all required fields. Omit optional fields with no answer. Field
names must be unique, start with a lowercase letter and contain at most
32 lowercase ASCII letters, digits or underscores. Use up to eight fields
and two to eight distinct values per choice. Fields default to optional.

## Access, limits and delivery

- `GET /v1/agent-tools/inputs` lists pending questions for the account
  in deadline order. `POST /v1/agent-tools/inputs/{id}/answer` accepts
  `{"answer":"staging"}` or `{"answer":{"service":"api"}}`. Use an authorized
  dashboard session or non-agent account key with deploy write access.
  App access is checked on both routes. Workload credentials, agent keys
  and MCP login keys cannot answer. Protect ordinary CLI credentials from
  agents that should not have them.
- The first valid answer or cancellation wins. A late or duplicate reply
  returns HTTP 409. An invalid answer returns HTTP 422 and leaves the
  question open. Only active production inboxes qualify. Revoked callbacks
  and changes to the owning app or organization prevent delivery.
- The default deadline is 24 hours. Use whole-second durations from `1s`
  through `24h`. Each account can have 32 pending questions and create
  up to 512 in a rolling 24-hour period.
- The encoded definition can use 1,600 bytes and the encoded answer 1,120
  bytes, including JSON escaping in RAP text. The encoded pair of call IDs
  is capped at 512 bytes. Keep larger context in the application.
- The service retains terminal requests for 24 hours. It retries inbox
  delivery with the same message ID. Inbox and conversation retention
  policies apply separately. Audit entries identify the actor and request
  without copying the question or answer.
