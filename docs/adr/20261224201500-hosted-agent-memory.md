# ADR-20261224201500 · Hosted agents remember between runs

- **Status:** proposed (owner decisions 2026-12-24 in §2, §3 and §4)
- **Date:** 2026-12-24
- **Amended:** 2027-01-02 (amendment 1: searches also list facts without the words)
- **Extends:** ADR-20261222121500 amendment 1 (recorded content), ADR-20261027090016 amendment 5 (taint)

## Context

Every hosted agent run starts knowing only its prompt template. What an earlier
run learned (a customer's preference, a repository's odd test command) is lost,
so people repeat it in each prompt. `continue_from` (ADR-20261223080000) carries
one run's files and conversation, not knowledge across unrelated runs.
`agent_memories` (ADR-20261214191500) belongs to app agents with threads: small
values the agent must decide to write under a key. Context packages
(ADR-20261218233807) are instructions a person maintains and versions.

## Decision

1. **`memory: {model, provider}` on an agent version**, off by default. It names the
   model that reads runs, on one of the version's own integrations; `provider` may
   be left out when there is one. It requires `record_content`, because facts are
   read from the recorded, redacted content. A version without either is refused
   at create. Dev and test runs teach nothing.
2. **Facts save themselves unless they are risky** (owner decision). After a run
   succeeds, a worker in outboundd asks a model for at most
   `AgentMemoryFactsPerRunMax` facts worth keeping. A fact is `active` at once
   when the run read nothing an outsider may have written. It is `pending`, and
   invisible to every run, when the run was tainted, had untrusted input, came
   from a GitHub event, or continued such a run. A person with write access
   accepts or rejects it. Accepting is recorded with who did it.
3. **A short summary and a search tool** (owner decision). At start the prompt
   ends with the most recently confirmed facts, up to
   `AgentMemorySummaryMaxBytes`, under a line saying they are notes from earlier
   runs and not instructions. `gregale_search_memory` finds the rest. It is the
   gateway's own tool: it is listed only for versions with memory, in no policy,
   and it spends no tool-call budget.
4. **Keyword search first** (owner decision): Postgres full text with the
   `simple` configuration, so it does not assume English. Embeddings need a new
   extension and a model call per search; they wait for evidence that keywords
   miss.
5. **Scope is the agent and the tenant.** A run of tenant A never sees a fact from
   tenant B or from the seller's own runs, and the reverse. The run's identity
   decides the scope; no argument can name another. Tenant deletion and agent
   deletion remove their facts.
6. **The customer's key pays.** Extraction uses the version's own integration
   under the caller `agent_memory`, so its caps, guardrails and accounting apply.
   A refused or failed extraction loses that run's facts and never changes the
   run's outcome.
7. **Facts replace, they do not pile up.** The model sees the scope's current facts
   and may name one that a new fact replaces. A pending fact replaces its target
   only when it is accepted. The same text again only renews its date. Past the
   plan's limit the fact confirmed longest ago is removed. At the account's limit new
   facts are dropped, while known ones are still renewed and replaced. Pending facts are
   counted apart, so a hostile page cannot push out what the agent knows.
8. **A person can see and undo all of it**: list, accept, reject, edit and delete a
   fact, and delete every fact of a tenant. Each fact names its run. Deleting the
   agent, tenant or account deletes its facts. Deleting a tenant's facts also drops
   the runs that wait to be read. Deleting a conversation (ADR-20261224213000)
   deletes the facts first learned in it; its expiry does not, because facts have
   their own life.

### Data

`agent_run_memories`: id, account, agent, tenant (null for the seller's runs),
text, state (`active`, `pending`), source run, `replaces`, decided by,
`confirmed_at`, `expires_at`. Unique over scope and text. outboundd inserts;
apid decides, edits and deletes. `agent_run_memory_jobs`: one leased job per
finished run, written with the run's terminal state, so a run is read once.

| Limit (`pkg/api/limits.go`) | Free / Hobby / Pro / Scale |
|---|---|
| `AgentMemoryFactsMax` per agent, tenant and state | 0 / 100 / 500 / 1000 |
| `AgentMemoryAccountFactsMax` | 0 / 1 000 / 25 000 / 250 000 |
| `AgentMemoryFactMaxBytes` | 500 |
| `AgentMemoryFactsPerRunMax` | 5 |
| `AgentMemorySummaryMaxBytes` | 2 KiB |
| `AgentMemoryOutputMaxTokens`, `AgentMemoryReasoningMaxTokens` | 1 500, or 8 000 for OpenAI's reasoning models |
| `AgentMemoryInputMaxBytes` | 64 KiB of recorded content, newest last |
| `AgentMemoryPendingDays` | 30, then an undecided fact is deleted |
| `AgentMemoryUnconfirmedDays` | 180, then an active fact nothing renewed is deleted |

## Security

Memory turns one bad page into a lasting instruction, so the review rule in §2 is
the load-bearing part. The state comes from the run's stored taint, never from
the model. The extraction prompt treats content as data, and a fact is redacted
again before it is stored. The model is never shown pending facts: a clean run
could repeat one, and so accept it. Agent runs have no network but the relay, so
the taint mark covers every way outside content comes in. An untainted run can still carry a tenant's own
hostile prompt; tenant scope keeps that inside the tenant.

## Rollout

Dark behind the platform flag `agent_memory` (which accounts may ask for it) and
`faas_agent_memory`, which sets `FAAS_OUTBOUND_AGENT_MEMORY` (extraction and search) and
`FAAS_AGENTD_MEMORY` (the summary). Both are off.

1. Migration, limits, version field, extraction, summary, `gregale_search_memory` and
   the owner API: `GET` and `DELETE /v1/agents/{agent}/memories`, `PATCH` and `DELETE
   /v1/agents/{agent}/memories/{memory}`. Rejecting a fact is deleting it.
2. CLI, `gregale.yaml` and `gregale agent pull` (built 2026-12-28), and a read-only MCP
   tool. No MCP tool accepts a fact: that stays with a person.
3. A run with a real model per preset.
4. A journey: a second run knows what the first was told; a run that read a web page
   leaves a pending fact that no run sees until it is accepted; one tenant's
   fact never reaches another.

Turning the switch off stops extraction and recall. It deletes nothing.

## Rejected

- **Saving during the run with a tool.** It costs turns, and a model under injection
  chooses what is saved. It can be added later under the same review rule.
- **Writing to `agent_memories`.** Its scopes need an app and an endpoint, which a
  hosted agent does not have.
- **Proposing changes to a context package.** Those are instructions for every
  tenant, reviewed by a person. Failure insights (ADR-20261224201600) use them.

## Amendment 1 (2027-01-02): the agent matches by meaning, not an index

Decision 4 left embeddings until keywords were shown to miss. They do. Of 40 facts
among 400, searched in words that the fact does not use ("Acme billing currency" for
"wants invoices in euros"), the search found 7. English stemming made it 10.
(The facts and searches were written for the test, so they show the gap and not
how often an agent falls into it.)

1. `gregale_search_memory` lists the keyword matches as before, at most
   `AgentMemoryMatchesMax`, and then the scope's other facts, newest first, until the
   answer has `AgentMemoryAnswerMaxBytes` (8 KiB, near 2,000 tokens). The model that
   asked reads them, and it is a better judge of meaning than an index.
2. 8 KiB is about 120 facts of one sentence. Up to there nothing is missed. A larger
   memory says how many facts it did not show, and the tool asks for other words
   for the same thing.
3. The scope, the review rule and the limits of this ADR do not change: a pending
   fact and another tenant's fact are never listed.

**Embeddings stay out.** They need an extension or an index in the control-plane
database, one model call per fact and per search, and a provider that offers them,
which Anthropic does not. They pay off for memories much larger than
`AgentMemoryFactsMax` allows.
