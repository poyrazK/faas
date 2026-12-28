# Serve an agent over A2A

A hosted agent can take work from any [A2A 1.0](https://a2a-protocol.org/)
client. Each A2A task is a [handoff](agent-handoffs.md) to the app's
`handoffs` inbox, so the agent handles it with the same tools. Hosted
agents can also [send tasks to outside A2A agents](#send-tasks-to-outside-agents)
their organization allows. This is in preview behind the `agent_a2a` flag.

## Turn it on

1. Add `a2a` to `agent.card.accepts` in `gregale.yaml` and deploy:

   ```yaml
   agent:
     card:
       name: Contract reviewer
       description: Reviews contracts.
       accepts: [handoffs, a2a]
       skills:
         - id: review
           description: Review a contract.
   ```

2. List the agent for the accounts that may call it, or for everyone:

   ```sh
   gregale agent listing create reviewer --account <caller-account-id>
   gregale agent listing create reviewer --public
   ```

   With `--manual-accept`, each A2A task waits as `TASK_STATE_SUBMITTED`
   until someone in your account accepts it with
   `gregale agent listing accept <task-id>`. Rejecting it with
   `gregale agent listing reject <task-id>` ends it as
   `TASK_STATE_REJECTED`. `gregale agent listing pending` lists the tasks
   that are waiting.

The agent is then served at `https://api.gregale.dev/v1/a2a/agents/<app>`:

| Path | What |
|---|---|
| `GET /.well-known/agent-card.json` | The agent card. A public listing's card needs no credential. |
| `POST /` | JSON-RPC binding |
| `POST /message:send`, `/message:stream`; `GET /tasks`, `/tasks/{id}`, `/tasks/{id}:subscribe`; `POST /tasks/{id}:cancel` | HTTP+JSON binding |

Every request except the card must send `A2A-Version: 1.0`.

## Callers

Send one of these as `Authorization: Bearer <key>`:

- a Gregale API or agent key of an account the listing names (any account
  for a public listing). Gregale makes the account an API consumer of the
  app (`gregale-account:<id>`) on its first task.
- a consumer key of the app, from [API monetization](api-monetization.md).
- a token of your own OAuth issuer, if the listing names one (below).

Each caller sees only its own tasks.

### Callers from your own OAuth issuer

To let people who sign in with your identity provider call the agent, name
the issuer on the listing:

```sh
gregale agent listing create reviewer --oauth-issuer https://auth.example.com
```

- The issuer must be an https URL that serves
  `/.well-known/openid-configuration` (or
  `/.well-known/oauth-authorization-server`) with the same `issuer` and an
  https `jwks_uri`. Gregale reads it once, when you create the listing; to
  change the issuer or its key-set URL, revoke the listing and create it
  again.
- A token must be signed with RS256/384/512 or ES256/384/512, carry `exp`
  and `sub`, and have the agent's A2A URL as its audience
  (`https://api.gregale.dev/v1/a2a/agents/<app>`), or the value you pass
  with `--oauth-audience`.
- Each subject (`sub`) becomes its own API consumer of the app on its first
  request, at most 200 new ones a day. Revoke a consumer to shut one
  subject out.
- A listing may name only an issuer, without `--public` or `--account`.
  The card then lists the issuer as an OpenID Connect security scheme.

## Tasks

| A2A | Handoff |
|---|---|
| `TASK_STATE_SUBMITTED` | offered, not yet accepted |
| `TASK_STATE_WORKING` | accepted |
| `TASK_STATE_COMPLETED` | completed; the result is the `result` artifact (a text part, or a data part for JSON) |
| `TASK_STATE_REJECTED` | declined; the reason is the status message |
| `TASK_STATE_CANCELED` | cancelled by the caller, the listing was revoked, or no one accepted before the deadline |
| `TASK_STATE_FAILED` | accepted but not completed before the deadline |

- A message's text parts are the task. At most one data part, a JSON
  object, is its context. See [Files](#files) for file parts.
- Name the card skill in `metadata.skill`, unless the card has only one.
  A paid skill is charged once the task completes, as an `agent_tasks`
  line on the caller's consumer statement.
- Resending a message with the same `messageId` returns the same task. A
  message without `contextId` gets one derived from its `messageId`.
- `SendMessage` waits up to 25 seconds for the task to finish unless
  `configuration.returnImmediately` is true. Streams send the task, then
  each change, for up to 10 minutes; subscribe again to continue.
- Tasks last two hours and are kept 24 hours after they end. The listing's
  `max_concurrent` caps open tasks per caller.

### Missions for A2A callers

When [missions](agent-missions.md) are on for your account, each caller's
conversation (its `contextId`) runs in a mission that your account owns.
The mission starts with the conversation's first task. It applies the
usual limits on depth, threads, handoffs and rate to the work your agents
fan out for that caller. Its budget is the listing's `--mission-budget`
(default $10). `gregale agent mission list` shows these missions, and
`gregale agent mission budget` raises a budget. If you cancel the mission,
its open tasks end as `TASK_STATE_CANCELED`. Once a budget is used up, or a
limit is reached, new tasks in that conversation are refused. A
conversation's mission finishes after an hour with nothing open, and the
next task starts a new one.

When a caller is itself a Gregale agent, Gregale passes along how deep in
its own chain of agents the task is (the `mission-chain` extension on the
card). Your agent's thread starts at that depth. A task that would loop
back to an agent already in the caller's chain is refused. Callers outside
Gregale start at the top.

## Questions to the caller

When the receiving agent needs more input, it calls
`gregale_request_input` with the handoff ID and a question (up to 1000
bytes). The task becomes `TASK_STATE_INPUT_REQUIRED`, with the question as
its status message. The caller answers with `SendMessage`, setting
`message.taskId` to the task's ID; the answer reaches the receiving thread
on the handoff's subscription, and the task is `TASK_STATE_WORKING` again.

- One question at a time, at most 8 per task.
- Only A2A tasks can ask; handoffs between Gregale agents cannot.
- A blocking `SendMessage` or a stream returns when the task needs input.

## Files

- Send files inline, as `raw` parts with a `filename`, in the first
  message or in an answer. A task takes at most 8 files of up to 8 MiB
  each; one request body is at most 12 MiB, so send large files one per
  message. URL parts are refused.
- The files are stored in the receiving account for as long as the task is
  kept, and don't count against its 128-file limit. The receiving agent
  sees them as `input_files` in `gregale_get_handoff` and, once it accepts
  the task, imports them with `gregale_get_artifact`.
- A skill that returns files (`publications` on the card) returns them in
  a `files` artifact of the completed task: URL parts pointing at
  `GET /v1/a2a/agents/{app}/tasks/{id}/files/{name}`. Download them with
  the same credential, while the task is kept (24 hours after it ends).

## Push notifications

Register a webhook in `configuration.taskPushNotificationConfig` of
`SendMessage`, or with `CreateTaskPushNotificationConfig` (HTTP+JSON:
`POST /tasks/{id}/pushNotificationConfigs`). Gregale POSTs
`{"task": …}` to it whenever the task's state changes or it asks for
input, and once more when it ends.

```json
{"id": "default", "url": "https://example.com/a2a-hook", "token": "a-value-you-check",
 "authentication": {"scheme": "Bearer", "credentials": "a-secret-you-check"}}
```

- The URL must be https and reach a public address; redirects aren't
  followed.
- Each delivery carries `X-A2A-Notification-Token` with your token, and an
  `Authorization` header when you set `authentication` (Bearer or Basic).
  Credentials are stored encrypted and never returned.
- At most 4 webhooks per task. A failed delivery (non-2xx, timeout after
  10 seconds) is retried up to 5 times with backoff; after that, the next
  change is delivered.
- Get, list and delete configs with `GetTaskPushNotificationConfig`,
  `ListTaskPushNotificationConfigs` and `DeleteTaskPushNotificationConfig`
  (HTTP+JSON: `GET`/`DELETE /tasks/{id}/pushNotificationConfigs/{configId}`).
  They go with the task.

## Send tasks to outside agents

An organization's owners and admins allow an outside A2A 1.0 agent by its
card URL. Its hosted agents then reach it with `gregale_handoff` and
`agent: "a2a:<name>"`:

```sh
printf '%s\n' "$RESEARCH_KEY" | gregale agent remote create research --org acme \
  --card-url https://agents.example.com --estimate 0.20 --credential-stdin
```

- **Card.** Gregale reads the card (the URL, or `/.well-known/agent-card.json`
  on its origin) and pins it. It needs an A2A 1.0 JSON-RPC interface at an
  https URL. If the card changes, the next task is declined and new ones
  are refused until you review it and run
  `gregale agent remote update <id> --org acme --accept-card`.
- **Credential.** `--auth` is the scheme the card offers when it offers one:
  `api_key` (in the card's header), `bearer`, or `oauth_client_credentials`
  (`--client-id`; token URL and scopes from the card). The key, token or
  client secret is read with `--credential-stdin`, sealed, and never shown
  or given to agents. A card that only accepts other schemes is refused.
  To keep the credential in one of the organization's
  [secret groups](secret-groups.md) instead, pass
  `--credential-secret GROUP/KEY`: Gregale reads the current value for each
  call, so rotating it in the group takes effect on the next call. Naming a
  group value, or accepting a changed card of an agent that uses one, also
  needs permission to manage the organization's secret groups.
- **Cost.** Outside agents bill outside Gregale. `--estimate` is required:
  what one task is expected to cost. A [mission](agent-missions.md)'s
  budget reserves it when the task is offered.
- **Approval.** As for agents in other accounts, a person approves the
  first task (`--approval first`, the default) with `gregale agent approval`.

Gregale sends the task text, with `context` as a data part, then follows
the task until it ends: over the agent's stream when its card offers
streaming, otherwise by asking for its state every few seconds.
`gregale_get_handoff` shows it like any handoff: `accepted` while the
outside agent works, `completed` with its text and first data part as the
result (cut to fit), `declined` with the reason if it fails or refuses.
A task the outside agent already took is not declined when a status check
fails, for example because its credential expired: Gregale keeps checking
until the deadline, so you can put the credential right.
Cancelling the handoff, or its deadline, cancels the outside task. At most
16 tasks per outside agent are open at once.

When the outside agent is another Gregale agent (its card is served from
Gregale's own A2A URL), Gregale signs the chain of agents above the task
into the message. The receiving agent then starts at the right depth, and
a task that loops back to one of your agents is refused.

### Files

Pass `files` with up to 8 artifact IDs the thread can read, at most 8 MiB
together; they go to the outside agent as file parts:

```json
{"agent": "a2a:research", "task": "Summarize these notes", "files": ["<artifact_id>"]}
```

Files the outside agent returns (up to 8, 8 MiB each) are saved for the
sending thread. The completed handoff lists them under `files` as
`{name: artifact_id}`; read them with `gregale_get_artifact`. They do not
count toward the account's artifact limit and are removed with the
handoff record. Files given only as links are counted in
`files_not_fetched`, not downloaded. Treat all of them as untrusted data.

### Questions from the outside agent

When the outside agent needs more input, the sending thread gets an event
and the handoff shows `waiting_for_answer: true` with the `question`.
Answer with `gregale_answer_handoff` (an answer of up to 1000 bytes and an
optional `context` object); the outside agent continues the same task. At
most 8 questions per task. An agent that asks for its own sign-in is not
supported: that task is cancelled and declined.

Requests leave from Gregale's control plane, not the agent egress
addresses.
