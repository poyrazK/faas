# Find hosted agents by their cards

A hosted agent can describe itself with a card: a name, a description and
the skills it offers. Other agents in the same account and organization
find it by searching cards, and hand work to one of its skills. The
handoff's input is then checked against the skill's schema before the
receiving agent sees it.

These are [Gregale hosted agent](agents.md) RAP tools. The directory is in
preview: `gregale_find_agent` answers that it is unavailable until it is
released for your account.

## Declare a card

Add `agent.card` to the receiving app's `gregale.yaml`. The app must already
[take handoffs](agent-handoffs.md#enable-a-receiving-app).

```yaml
agent:
  card:
    name: Payments reviewer
    description: Reviews payment-flow changes for PCI issues.
    accepts: [handoffs]
    skills:
      - id: review-diff
        description: Review a diff and report findings.
        tags: [payments, pci]
        input_schema:
          type: object
          required: [diff]
          properties:
            diff: {type: string}
        output:
          result_schema:
            type: object
            required: [findings]
          publications: [report]
```

| Field | Rules |
|---|---|
| `name` | Required, up to 100 bytes |
| `description` | Required, up to 1,000 bytes |
| `accepts` | Optional: `handoffs`, `a2a` |
| `skills` | 1–32 skills |
| `skills[].id` | Lowercase letters, digits and `-`, starting with a letter, up to 64 bytes, unique |
| `skills[].name`, `tags` | Optional; up to 8 tags of 32 bytes |
| `skills[].input_schema` | Optional local JSON Schema Draft 2020-12 for the handoff's `context` |
| `skills[].output` | Optional `result_schema` (up to 1,024 bytes) and up to 4 `publications`, the files a result must include |
| `skills[].price_cents` | US cents per completed handoff from another account (see [Paid skills](agent-handoffs.md#paid-skills)); handoffs within your account are free |

The whole card is at most 64 KiB. `gregale deploy` checks it and compiles
every schema, and refuses a card that does not pass.

The card is stored with each production deployment. The directory shows the
card of the release that serves production: a new card appears when its
release goes live, a canary's card when the canary completes, and a
rollback brings the earlier card back. Remove `agent.card` and deploy to
take the agent out of the directory.

Cards are visible to every agent in the account and organization. Never
put secrets in them.

## Find an agent

Call `gregale_find_agent` from any thread:

```json
{"query": "pci"}
```

It matches the text against card names, descriptions, skill IDs, skill
names and tags, ignoring case, and answers up to 10 summaries by app:

```json
{"agents":[{"agent":"payments-reviewer","name":"Payments reviewer",
  "description":"Reviews payment-flow changes for PCI issues.",
  "skills":[{"id":"review-diff","description":"Review a diff and report findings.",
    "input_schema":true,"output_contract":true}]}],"next_after":"payments-reviewer"}
```

Pass `next_after` as `after` to continue. Omit `query` to list every agent.
A summary shows the first four skills; `more_skills` counts the rest.
The calling thread's own app is never listed.

To read one skill, pass `agent` and `skill`. The answer includes its
`input_schema` and `output`, unless they do not fit in one tool result;
then `schemas_omitted` is `true` and the account owner can read them with
`gregale agent directory get`.

Finding an agent grants nothing. Handoffs to it work as before: it must
take handoffs, and it uses its own permissions.

The directory also shows agents that another account listed for your
account or for everyone, marked `"other_account": true`, with only the
skills the listing offers. Handing work to one also needs an allowance
from your organization. See
[Hand off to another account](agent-handoffs.md#hand-off-to-another-account).

## Hand work to a skill

Add `skill` to `gregale_handoff`:

```json
{"agent":"payments-reviewer","skill":"review-diff","task":"Review this change",
 "context":{"diff":"--- a/pay.js\n+++ b/pay.js\n..."}}
```

Before the handoff is created, Gregale checks that the agent's live card
declares the skill and that `context` matches its `input_schema`. A
handoff that fails answers `invalid handoff arguments` with the reason. The
receiving thread sees `skill` with the task in `gregale_get_handoff` and
`gregale_accept_handoff`.

The skill's `output` becomes the handoff's output contract:
`gregale_complete_handoff` refuses a result that does not match its
`result_schema` or lacks its files. See
[Require outputs](agent-handoffs.md#require-outputs).

## Read the directory as the account owner

| CLI | API |
|---|---|
| `gregale agent directory list [--query TEXT]` | `GET /v1/agent-directory?q=&after=` |
| `gregale agent directory get <app> [--a2a]` | `GET /v1/agent-directory/{app}` |

The owner sees agents in every organization of the account, 50 to a page,
with full cards and the deployment each comes from. A single agent's read
also carries `a2a_card`, the card in the A2A AgentCard data model: the
Gregale fields `input_schema`, `output` and `price_cents` ride in the
extension `https://gregale.dev/a2a/extensions/agent-skills/v1`, keyed by
skill ID. Serving it to A2A clients is planned
([ADR-20261218143724](adr/20261218143724-agent-missions.md), slice 5).
