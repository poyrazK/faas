# ADR-20270101104445 · A person takes over a chat with a sold agent

- **Status:** proposed (owner decisions 2027-01-01)
- **Date:** 2027-01-01
- **Extends:** ADR-20261222164500 (agents sold to customers),
  ADR-20261224213000 (conversations), ADR-20261231165000 (the widget)
- **Capability:** `agent-offers`, internal. Off until it is on.

## Context

Customers and website visitors chat with an agent a seller offers. When the
agent is stuck or wrong, nobody else can answer in that chat: only the customer
may send messages to it, and every message starts a run.

## Owner decisions (2027-01-01)

1. **Who brings in a person:** the customer with a button, the agent, or the
   seller. The seller turns it on per agent; it is off by default.
2. **Where the person answers:** on an inbox page Gregale hosts, opened from an
   emailed link, without a Gregale account. The API, CLI and a webhook too.
3. **Meanwhile:** the agent keeps answering at the normal price until the
   person joins. Then it is quiet until the person hands the chat back. What is
   said to and by the person is free for the customer.

Everything else below is this ADR's proposal.

## Decision

### 1. A takeover

A takeover is one row of `agent_chat_takeovers`: `waiting`, `joined`, then
`ended`. A conversation has at most one that has not ended. Asking again while
one waits returns the same one.

- A seller joins any customer's chat of an agent that has it turned on, asked
  or not. The first person to join has the chat; another gets a conflict that
  names who has it.
- Joining lets a running turn finish, since the customer pays for it. Messages
  that wait for a turn go to the person instead.
- `waiting` ends after 24 hours. When a customer's message has waited 30
  minutes for the person who joined, the agent takes the chat back, and the
  chat says so. The customer sends the message again if it still matters;
  starting a run from it would charge for something the customer did not ask
  the agent.

### 2. Messages

A message to the person is stored as the customer's own, with the reason it got
no run: `to_person`. Everything that queues, starts, counts or charges a message
already skips one with such a reason, so an `agentd` of an older release cannot
start a run for it. What the person writes has the role `person`.

Both count toward the messages a conversation can hold. Neither counts toward a
conversation's paid messages, a visitor's messages, or any limit a day.

When the agent goes on, its next prompt holds what was said meanwhile, like any
message it has not seen. An edit (`replaces`) is refused once a person wrote
after the message, because it would take the person's words out of the chat.

### 3. The agent asks

`gregale_ask_person` is the gateway's own tool, beside `gregale_ask_user`. Only
turns of a customer's conversation list it, and only when the offer has it on.
It takes a reason the person reads, and does not wait.

### 4. The inbox

`PUT /v1/account/agent-inbox` names up to 10 people by name and email. Customers
read the name. Each waiting takeover sends one email to all of them.

The inbox is its own page with its own cookie and routes. A session of it
reaches only the chats of its account's agents that have this turned on: read,
join, answer, hand back. It opens no customer page, run, bill or setting.

A link is used once and lives one hour. After that the page asks for an address
and mails a new link, answering the same whether or not the address is known.
Taking a person off the list ends their sessions and links.

### 5. Telling the customer

The chat shows that a person was asked for, joined by name, and left. A customer
with a confirmed email address gets one email per takeover when the person first
answers. A visitor has no address, so they see the answer only in the chat.

The account event `agent_chat.person_requested` carries the conversation, agent,
customer and who asked. It does not carry what was said.

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `AgentInboxPeopleMax` | 10 |
| `AgentInboxLinkTTLSec` | 1 hour |
| `AgentInboxSessionTTLSec` | 8 hours |
| `AgentInboxNoticesPerDay` | 200 takeovers per account |
| `AgentTakeoverWaitSec` | 24 hours |
| `AgentTakeoverIdleSec` | 30 minutes |
| `AgentTakeoverReasonMaxBytes` | 500 |

Past the notices of a day, chats still wait in the inbox and send the webhook.

## Rejected

- **Queueing the customer's messages for the agent to answer later.** Each one
  would start a charged run after the person had already answered.
- **A Gregale account for each person who answers.** It would give support
  staff access to the seller's apps and bills.
- **Starting the agent by itself when the person is away.** It would charge for
  a message that was meant for a person.

## Consequences

- Turn it on only once every `apid` and the gateway run a release with it. An
  older `apid` would start a run for a message sent to a person.
- The seller's staff read what customers write. The chat names the person, and
  the seller's own privacy terms must cover it.
