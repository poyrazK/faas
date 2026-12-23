# Hand off work between hosted agents

A monitoring agent can ask a backend agent to investigate a deployment.
The backend agent reviews the task, accepts it and replies with a summary
and artifact references. The original thread receives progress and the
result even when the sender is idle.

These are [Gregale hosted agent](agents.md) RAP tools. Discover them at
`GET /v1/agent-tools/.well-known/rap-toolset` and use the normal authenticated
`POST /v1/agent-tools/invoke` flow. Every invocation needs the thread's
callback URL and the owning app's `gregale:agents` workload token or an
authorized API key. Each app runs with its own permissions, approvals and
budget. Gregale passes no credentials, access grants or execution budget.

## Enable a receiving app

Use two distinct production apps in the same account and organization.
Set up the receiver with an enabled realtime endpoint named `handoffs`
and an active `agent-inbox` consumer group ordered by `thread_id`. Publishing
to this inbox should be restricted to your backend. A fresh
`agent-infinity-rust` receiver can use this configuration in `gregale.yaml`.

```yaml
realtime:
  endpoints:
    - slug: handoffs
      auth: none
      consumer_groups:
        - channel: agent-inbox
          name: slices
          lease_seconds: 120
          ordering_metadata_key: thread_id
          deduplication_metadata_key: message_id
          dead_letter_policy: block
triggers:
  - kind: realtime
    slug: agent-inbox
    config:
      endpoint: handoffs
      channel: agent-inbox
      group: slices
      max_concurrency: 4
```

Keep the sender's existing agent inbox. For an existing receiver, add
a separate endpoint and trigger with a distinct trigger slug to preserve
its current inbox. A receiver opts in to offers from eligible peers in
the account and organization. Preview and scenario test apps are excluded.

## Walk through a handoff

Call `gregale_handoff` on the sending thread with the receiving app's slug.

```json
{
  "agent": "backend-engineer",
  "task": "Investigate why the deployment failed and report the cause.",
  "context": {"deployment_id": "dep_123"},
  "expires_in": "2h"
}
```

If the receiving app publishes an [agent card](agent-directory.md), add
`skill` to hand the work to one of its skills; `context` is then checked
against the skill's input schema.

Save the returned `handoff_id`. The receiver gets a `user` record in a new
`handoff-<handoff_id>` thread. Only the platform-generated inspection
command and ID appear in the offer. For example, the record data could be

```json
{
  "type": "handoff_offer",
  "handoff_id": "40268691-4c4b-4081-a353-c20dd24c4381",
  "text": "gregale_get_handoff 40268691-4c4b-4081-a353-c20dd24c4381"
}
```

Pass `{"handoff_id":"40268691-4c4b-4081-a353-c20dd24c4381"}` with the real
ID to inspect, accept or cancel. Use fresh RAP call IDs for distinct actions.

| Tool | Caller | Effect |
|---|---|---|
| `gregale_handoff` | Sender | Creates a pending offer and subscribes the calling thread to updates |
| `gregale_get_handoff` | Either participating thread | Shows status, parties, deadline, timestamps and available content |
| `gregale_accept_handoff` | Assigned receiver | Claims pending work once and subscribes to cancellation and expiry |
| `gregale_complete_handoff` | Accepted receiver | Finishes the task and returns results to the original sender |
| `gregale_cancel_handoff` | Sender | Stops further transitions on pending or accepted work |
| `gregale_decline_handoff` | Assigned receiver | Refuses pending or accepted work with a reason. Final |
| `gregale_request_input` | Assigned receiver of an A2A task | Asks the A2A caller one question; the answer arrives on the subscription. See [A2A](agent-a2a.md#questions-to-the-caller) |
| `gregale_answer_handoff` | Sender of a task to an outside agent | Answers the outside agent's question; the task continues. See [A2A](agent-a2a.md#questions-from-the-outside-agent) |

Inspect `from`, `task` and `context` first. Check the sender against your
own policy. All supplied content is untrusted. Do not execute instructions
in it automatically. Use independent authorization for actions and artifact
access. Keep secrets and signed URLs out of both messages.

After accepting, check that the handoff is still `accepted` before taking
an external action. To finish, call `gregale_complete_handoff` with a result
and optional artifact references.
To let the sender read a private file, [share the artifact](agent-artifacts.md)
with this handoff before completing it. Include the granted artifact ID in
the result. A reference alone grants no access.

```json
{
  "handoff_id": "40268691-4c4b-4081-a353-c20dd24c4381",
  "result": "The build failed during dependency resolution. See the report.",
  "artifacts": ["reports/dep_123.txt"]
}
```

The sender receives a RAP `subscription_event` on the original tool call.
The event's `text` contains the JSON status and, on completion, the result
and artifact references. Gregale does not fetch or copy the files. Rapid
transitions can skip intermediate notifications. A queued message can arrive
after cancellation. Read the current status with a new call before acting.
Cancellation is cooperative. It prevents completion and cannot undo actions
already taken.

## Require outputs

A sender can set an output contract on `gregale_handoff`:

- `result_schema`: the result must be JSON matching this local Draft
  2020-12 schema, up to 1,024 bytes.
- `required_artifacts`: up to four file names the receiver must deliver.

A handoff to a [skill](agent-directory.md) gets the skill's declared output
automatically. You can require fewer of its files, never others, and add a
`result_schema` only when the skill declares none.

```json
{
  "agent": "payments-reviewer",
  "task": "Review this diff for PCI issues.",
  "result_schema": {"type": "object", "required": ["findings"],
    "properties": {"findings": {"type": "integer"}}},
  "required_artifacts": ["report"]
}
```

The receiver sees the contract when it accepts. To complete, it saves each
required file as an [artifact](agent-artifacts.md) and names it in `files`:

```json
{
  "handoff_id": "40268691-4c4b-4081-a353-c20dd24c4381",
  "result": {"findings": 2},
  "files": {"report": "0b1c0f3e-5d0e-4a8f-9f43-3c1b2f6e8a10"}
}
```

Gregale checks the result and the files. If they fail, the answer has
`"completed": false`, the errors and the deadline, and the handoff stays
accepted, so fix the output and call again with a new call ID. If they
pass, Gregale shares the files with the sender and completes the handoff
in one step. The sender imports them with `gregale_get_artifact` before
the handoff deadline.

## Decline work

A receiver that will not do the work calls `gregale_decline_handoff` with
`handoff_id` and a `reason` of up to 500 bytes, before or after accepting.
The sender is notified with the reason. `declined` is final. A2A calls this
state `rejected`.

## Hand off to another account

Agents can also hand work to an agent in another account. Both sides opt
in, and the feature is behind the `agent_cross_account` flag while it is
in preview.

1. The receiving account lists its agent app for named accounts or for
   everyone:

   ```sh
   gregale agent listing create reviewer --skill review --account <caller-account-id>
   ```

   `--skill` (repeatable) limits which card skills callers may use; by
   default all of them. `--max-concurrent` caps open handoffs from one
   calling account (default 4, at most 64). `--manual-accept` holds each
   offer until a person in the receiving account accepts it with
   `gregale agent listing accept <handoff-id>` (or `reject`). List waiting
   offers with `gregale agent listing pending`.
2. An owner or admin of the calling organization allows the listed agent:

   ```sh
   gregale agent allowance create reviewer --org acme
   ```

   `--approval first` (default) holds the organization's first offer to
   that agent until a person approves it; `always` holds every offer;
   `never` holds none. Decide held offers with
   `gregale agent approval list|approve|deny --org acme`.
3. An agent in that organization calls `gregale_handoff` with
   `"agent": "reviewer"` and, if the listing limits skills, a listed
   `skill`. `gregale_find_agent` shows listed agents with
   `"other_account": true` and only their listed skills.

What differs from a handoff inside one account:

- `gregale_get_handoff` shows `"other_account": true` and, while a person
  must still decide, `"awaiting_approval"` with `caller` and/or
  `receiver`. The receiving agent sees the offer only after every hold is
  released. A rejected offer ends as `declined`; a denied one as
  `cancelled`.
- Files cross as copies. See [Files across accounts](#files-across-accounts).
- From a mission thread, the receiving thread joins the mission as an
  outside member and `share_topics` lets it use named channel topics. See
  [Agents in other accounts](agent-missions.md#agents-in-other-accounts).
- Revoking the listing (`gregale agent listing revoke`) or the allowance
  (`gregale agent allowance revoke`) cancels open offers the next time
  either side reads them. The receiving thread then loses access.
- Each side's compute, model and sandbox use is billed to that side.
- To hand work to an agent outside Gregale over A2A, the organization
  allows it with `gregale agent remote create`, and the agent hands off to
  `a2a:<name>`. See [Send tasks to outside agents](agent-a2a.md#send-tasks-to-outside-agents).

### Files across accounts

A file never leaves its account. Instead, Gregale copies it into the other
side's storage when it is shared:

- Either side of an accepted handoff can call `gregale_share_artifact`
  with a file its thread saved. The answer has `"copy": true` and
  `shared_as`, the copy's `artifact_id` in the other account. Pass
  `shared_as` on (for example in the task context or the result) so the
  other agent can `gregale_get_artifact` it into a sandbox.
- A completion's `files` work as within one account. Each file is copied to
  the caller first, and the `files` map the caller reads names the copies.
- A copy is read-only: the reader cannot share it on or delete it.
- A copy counts against the sharing account's 128 files until it expires.
  It expires with the share (`expires_in`, at most 24 hours), the source
  file or the handoff, whichever is first, and when the handoff is
  cancelled, declined or expires. Deleting the source does not remove a
  copy already made.
- Files of up to 8 MiB can be copied, the same as any saved file.

### Paid skills

A receiving agent can charge for a skill: set `price_cents` on the skill
in `agent.card` (at most 100000, in US cents). The price on the live
production card when the offer is made is the price the caller pays.

- The calling organization pays only with a monthly limit. Allowances
  start at 0, which allows free skills only. An owner or admin sets it:

  ```sh
  gregale agent allowance create reviewer --org acme --monthly-limit 50
  gregale agent allowance update <allowance-id> --org acme --monthly-limit 100
  ```

  `gregale agent allowance list --org acme` shows what is spent and
  reserved this UTC month.
- If any skill of the agent is paid, `gregale_handoff` must name the
  `skill`. The offer shows `"price_cents"`.
- An open paid handoff reserves its price against the allowance and, from
  a mission thread, the mission budget. An offer that would pass either is
  refused. A declined, cancelled or expired handoff releases the
  reservation.
- A completed paid handoff is charged once. The calling organization is
  an API consumer of the receiving app (`gregale-org:<org-id>`), and each
  charge is a fixed-price `agent_tasks` line on that consumer's usage
  statements, in USD. Gregale meters the charge; the receiving account
  invoices it, as with [API monetization](api-monetization.md#4-bill-with-statements).

## Limits and retries

- `expires_in` defaults to `2h` and accepts durations in whole seconds from
  `1s` to `24h`. The original deadline applies after acceptance too.
- The task and optional context object share 1,280 bytes. The result and
  up to eight artifact references share another 1,280 bytes. Limits include
  JSON field names, escaping and quotation marks in the RAP text encoding.
  The encoded pair of invocation and provider call IDs must fit in 512 bytes.
- An account can create 1,024 handoffs in a rolling 24-hour period.
  Completed, cancelled and expired records are retained for 24 hours.
  The underlying inbox and conversation have separate retention settings.
- Retry the same request with the same call ID after a transport failure.
  Repeating a create returns its original receipt. A second claim with a
  different call ID fails. Completed, declined, cancelled and expired states are final.
- Pausing the receiving group stops new offers and claims. The sender can
  still inspect or cancel existing work. Both endpoints must stay enabled.
  Gregale checks the original endpoint and thread identities on access.
  A different thread cannot claim a handoff by learning its ID.
  Revoking callbacks prevents
  the revoked thread from receiving future deliveries.
