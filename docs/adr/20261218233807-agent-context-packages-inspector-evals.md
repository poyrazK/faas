# ADR-20261218233807 · Agent contexts, part 2: context packages, a context inspector and context evaluations

- **Status:** proposed. Owner decisions 2026-12-18:
  - **Delivery:** pull by default. Agents read `/context`, MCP resources or the HTTP API themselves. Gateway injection is available only when the builder opts in.
  - **Product:** inside Gregale Agents, behind its own capability `agent-contexts`.
  - **First customers:** builders running their own agent loop, and hosted Gregale agents, both from the first slices.
  - **Capture:** content capture stays opt-in per integration (ADR-996). The inspector works on metadata without it.
  - **Injection placement:** the rendered package goes at the start of the system prompt, followed by its own cache breakpoint.
  - **Relation to ADR-20261027090019:** this ADR amends it. There is one "context" concept.
  - **Sharing in version 1:** the account and its organization only. There is no cross-account sharing or public registry.
  - **Round 3 (2026-12-18):** context-run captures keep up to 1 MiB per body, with a lower daily count. Per-segment token counts are shown for every model and marked approximate where the provider reports only a total. Runs with no outcome are left out of success-rate judging.
- **Date:** 2026-12-18
- **Amends (when accepted):**
  - ADR-20261027090019 §1, §2 and §3. A context may name **packages** besides its repository and dependencies. A context version gets a third read-only image, the **context image**, mounted at `/context`.
  - ADR-20261027090015 §1. Preset snapshots carry three empty context drive slots, not two.
  - ADR-996. On an integration with capture on, calls of a context run keep up to `AgentContextCaptureMaxBytes` (1 MiB) per body, at most `AgentContextCapturesPerDay` (100) a day per integration. Other calls keep 32 KiB and 1,000 a day (§5).
  - ADR-1437. A request with an injected package gets a breakpoint after the package (§3), even when the caller set its own breakpoints, within the providers' limit of four.
- **Builds on:**
  - ADR-20261114180740 (managed prompts: versions, live and previous live, canaries, evaluations, stats);
  - ADR-996 and ADR-997 (content capture, redaction, replay);
  - ADR-1431 (evaluations and the judge, access tokens for callers outside Gregale);
  - ADR-1435 (request rewriting before admission) and ADR-1437 (automatic prompt caching);
  - ADR-20261214191500 (scoped agent memory: the writable tier);
  - ADR-20261122132055 (persistent sandbox sessions and N-way forks);
  - ADR-20261215190241 (AI cost per experiment variant);
  - ADR-101 (secret scan), ADR-1250 (management MCP resources), ADR-20261023115741 (capability flags).
- **Related, not on main:** ADR-20261218143724 (agent missions, branch `feat/agent-missions-adr`). Inheritance across agents (§9) will use mission handoffs once they merge.

## Context

What an agent is shown decides most of what it does well. That means instructions, conventions, examples, skills and earlier decisions. Builders hand-roll it today. They keep prompt files in a repository, paste them into system prompts, and cannot see which parts reached the model on a given turn. They also cannot tell whether a change to that text made the agent better.

ADR-20261027090019 made the *environment* part of context a platform object: code and dependencies built once into read-only drives. It left out the *knowledge* part, the text an agent reads. It also offered no way to see or measure what the model received.

Gregale already owns most of the pieces:

- **The AI gateway sees every model call** of an app, an agent run, or any outside caller with an access token (ADR-1431). It parses every request body before admission (ADR-1435), and it settles input, cached and cache-write tokens per call.
- **Managed prompts** are versioned, diffable recipes with live and previous-live versions, canaries with automatic rollback, per-version stats and judged evaluations. A prompt is a single template, though, not a bundle of files with dependencies.
- **Captures and replay** (ADR-996/997) keep redacted request and response bodies. The limits are the first 32 KiB, 3 days, and 1,000 calls per integration per day. Replay resends a capture to another target.
- **Agent memory** (ADR-20261214191500) is the writable, scoped store for what an agent learns.
- **Forks** (ADR-20261122132055) start N sessions from one capture. That gives identical starting states for repeated trials.

Gregale builds no agent loop: builders bring their own harness (Claude Code, Codex, OpenCode, any image). So Gregale cannot decide *when* a piece of knowledge enters a conversation. The agent decides, by reading. Gregale can make reading cheap, give builders an opt-in way to place fixed text, show what reached the model, and measure versions against each other.

## Decision

### 1. A context package is a versioned bundle of text files

- **Ownership.** A package belongs to an account or an organization. Its name is a DNS label, unique per owner.
- **Versions.**
  - `agent_context_packages` holds the name, an optional description, the live version and the previous live version.
  - `agent_context_package_versions` holds immutable versions numbered from 1. Each version stores its manifest, its file list (path, size, SHA-256, token estimate) and an optional note.
  - File bytes live in the account's object storage under a content-addressed prefix. They count against the plan's included object storage, as context images do (ADR-20261027090019).
- **Layout.** These top-level directories have a meaning. Any other path is plain knowledge.
  - `instructions/`: always-relevant guidance. Pinned by default (§3).
  - `knowledge/`: reference material, read on demand.
  - `examples/`, with `examples/good/` and `examples/bad/` when used.
  - `skills/<name>/SKILL.md`: the Agent Skills layout (front matter with `name` and `description`, plus files beside it). It is copied unchanged, so a package's skills work in harnesses that already load skills.
- **Manifest.** `context.yaml` at the root:
  - `name`, `description`;
  - `requires:` a list of `name@N` or `name@live` of the same account or its organization;
  - `pinned:` paths, or path globs, rendered for injection. Default: `instructions/**`;
  - `overrides:` paths this package replaces in a dependency;
  - `budget_tokens:` an advisory budget, used only for warnings (§5).
- **Allowed content.** Text only in version 1: UTF-8 files with no NUL bytes. A version has at most `AgentContextFilesMax` (1,024) files and `AgentContextVersionBytesMax` (16 MiB). Push refuses binaries with `400 agent_context_binary_file`.
- **Secret scan.** The ADR-101 scanner runs on push. A finding refuses the push with `422 agent_context_secret_found` and names the path and rule, never the value.
- **Pushing.**
  - `POST /v1/agent-contexts/{name}/versions` takes a tar archive.
  - Behaviour mirrors managed prompts: the first version becomes live; later versions become live only with `"live": true`.
  - A push identical to the latest version (same file digests and manifest) returns that version with `200`, so `gregale agent context push` can run on every deploy.
  - Each package keeps `AgentContextVersionsMax` (200) versions. Pushing one more deletes the oldest version that is neither live, previous live, in a canary, nor named by a resolution that is still retained.
- **Going live.**
  - `PUT …/live {"version": N}` makes a version live.
  - `gregale agent context rollback` puts the previous live version back.
  - `diff` compares two versions file by file.
- **Resolution.**
  - Resolving a package walks `requires` to exact versions: depth ≤ 8, ≤ 32 packages in total.
  - It refuses a cycle with `409 agent_context_cycle`.
  - It refuses two packages that supply the same path with `409 agent_context_path_conflict`, which names the path and both packages. The exception is a path the root package lists in `overrides`.
  - The result is an immutable **resolution** (`agent_context_resolutions`, ID `ctxres_…`): the ordered, exact package versions and the merged file list.
  - The resolution's digest identifies it. Resolving the same inputs again returns the same resolution.
- **Sharing.** Packages and dependencies resolve only within the account and its organization (owner decision).
  - Organization members can read organization packages.
  - Pushing, promoting and deleting follow the organization's existing write roles.
- **CLI.** `gregale agent context push|list|get|diff|resolve|promote|rollback|rm`.

### 2. Pull delivery: the agent reads its context

One resolution is served three ways, from the same bytes:

1. **HTTP.** `GET /v1/agent-contexts/{name}/versions/{v}/files/{path}`, `GET …/index` and `POST …/search`.
   - Search is literal or keyword search over file text, bounded like agent memory search. There is no embedding service in version 1.
   - It needs the `agent-contexts:read` scope.
   - Outside callers use an API key or a workload identity. Agent runs and sessions use the capability gateway (ADR-20261027090016).
2. **MCP.**
   - The management MCP and hosted MCP list resources `gregale://context/{name}/{version}/{path}`.
   - They also add three read tools: `gregale_context_index`, `gregale_context_read` and `gregale_context_search`.
   - Resources cost nothing per turn (ADR-1250). The index tool returns each file's path, title, description and token estimate, so an agent can decide what to read.
3. **A `/context` drive for hosted agents.**
   - A run or session that names a context gets a third read-only ext4 image, built from the resolution by the ADR-20261027090019 image pipeline and mounted at `/context`.
   - guest-init writes nothing there. The image carries a generated `/context/INDEX.md`, the same content as the index tool.
   - What the agent learns goes to agent memory (ADR-20261214191500), never to `/context`.

**Read events.** An HTTP or MCP read that carries a context run (§4) records a read event: the path, the version and the bytes. Reads from the `/context` drive are reads of a block device. They are not observed, and the inspector says so for drive-delivered runs.

### 3. Opt-in injection: the gateway prefixes pinned parts

- **Opting in.** A call opts in with `X-Gregale-Agent-Context: <name>@<N|live>`, or through an AI binding or route that names `context` and `inject: pinned`. A call that names no context is never changed.
- **What is rendered.** The gateway renders the resolution's pinned files, in resolution order, into one text block. Each file is preceded by a `<!-- context: package@N/path -->` line.
- **Placement** (owner decision: prefix):
  - **Anthropic Messages, Vertex and Bedrock Claude:** a new first system block. If the caller's system prompt is a string, it becomes the second block.
  - **OpenAI chat format:** a new first `system` message.
  - **Responses API:** prepended to `instructions`.
  - **Converse:** a new first system entry.
- **Caching.**
  - The injected block gets its own cache breakpoint (ADR-1437 wire forms) when it reaches `OutboundAIPromptCacheMinTokens`. This applies whatever `auto_prompt_cache` says and even when the caller set its own breakpoints, unless the request already holds four, in which case none is added.
  - The pinned text changes only with the version, so the prefix stays cached across turns, across agents and across runs.
- **Before admission.** Injection happens in the ADR-1435 rewrite step, before admission. The added tokens are reserved, capped and billed like any input.
- **Size.**
  - A resolution whose pinned text exceeds `AgentContextInjectMaxBytes` (128 KiB, about 32,000 tokens) cannot be bound: `422 agent_context_pinned_too_large`.
  - A per-call header naming such a resolution is refused with the same code.
- **Response headers.** The response carries `X-Gregale-Agent-Context: <name>@<N>;res=<ctxres_…>`, so the caller always sees what was added.
- **Unsupported calls.** Embeddings, image, audio and batch calls are never injected. A header on them answers `400 agent_context_injection_unsupported`.

### 4. Context runs tie model calls to a context

- **Own-loop builders.** A context run is named by `X-Gregale-Context-Run: <key>` on gateway calls and context reads.
  - The key is chosen by the caller: at most 128 bytes, printable ASCII, scoped to the account. A row is created on first use.
  - The first call that names a context (by header, binding or injection) pins the run's resolution. A later call naming a different resolution is recorded as a **context change** on the timeline, not refused.
- **Hosted agents.** Agent runs and sandbox sessions are context runs automatically. Their key is the run or session ID, and their resolution is the one the run or session named.
- **Outcome.** `POST /v1/agent-contexts/runs/{key}/outcome {"result": "success"|"failure"|"abandoned", "score"?, "note"?}` records the run's result. One outcome per run; a later post replaces it.
  - Hosted agent runs record `success` or `failure` from their exit status. The builder can overwrite it.
  - Outcomes are what canaries and evaluations compare (§7).
  - **A run without an outcome** still counts toward tokens and cost per run. It is left out of success rates and is never treated as a failure (owner decision).
- **Retention.** Context runs and everything under them are kept `AgentContextRunRetentionDays` by plan (Hobby 7, Pro 30, Scale 90). A bounded skip-locked sweep removes them.

### 5. The context inspector shows what reached the model

- **Segmenting each request.** For every gateway call of a context run, outboundd segments the request body it already parsed for admission. The segment kinds are:
  - injected context;
  - the caller's system prompt;
  - each tool definition;
  - each message, by role;
  - each tool result, keyed to its tool name through the matching tool use;
  - images and documents.
- **Per segment, outboundd records:**
  - the byte count;
  - a token estimate (four bytes per token, then scaled per call so that the segments add up to the provider's reported input tokens);
  - whether the segment fell in the cached prefix;
  - a digest: an HMAC-SHA-256 of the segment text, keyed per account. It lets turns be compared without storing text. The key stops cross-account correlation and dictionary guesses by anyone without the key.
- **Limits.** At most `AgentContextTurnSegmentsMax` (256) segments per turn. The rest fold into one `other` segment.
- **Storage.** Turn rows go to `agent_context_turns`. They hold no content.
- **Writes.**
  - Rows are written in the settle path in batches, never in admission. `TestAIGatewayRoundTripBudget` keeps its counts.
  - Segmenting is CPU only, bounded by the existing request-size limits.
- **Token counts.** Totals are the provider's reported input tokens and are exact. A per-segment count is exact only where Gregale can count the segment itself. Otherwise it is marked `approx` in the API (`"estimate": true`) and in the CLI and console (owner decision).
- **Content.**
  - Capture stays opt-in per integration (owner decision). On an integration with capture on, context-run calls keep up to `AgentContextCaptureMaxBytes` (1 MiB) of each request and response body, at most `AgentContextCapturesPerDay` (100) such calls per integration per UTC day, for the same 3 days (owner decision).
    - That is at most about 200 MiB a day per integration (1 MiB × 2 bodies × 100), about three times ADR-996's 64 MiB. Captures live in Postgres (ADR-996), so the control-plane database holds up to about 600 MiB per capturing integration across the 3 days. The usage audit before beta checks this against the database's headroom.
    - Redaction, truncation marking and replay rules are unchanged.
    - Once the context-run count is used, a call falls back to the ordinary 32 KiB capture within ADR-996's 1,000-call count.
  - The inspector links each segment to its text inside the capture.
  - Without capture, or beyond the cut, the inspector shows sizes, kinds, tool names, digests and diffs, and says the text was not kept.
- **What the inspector derives from these rows:**
  - **Turn diffs:** segments added, removed or unchanged since the previous turn, by digest.
  - **Duplicates:** the same digest twice or more in one turn, with the tokens they cost.
  - **Budget:** turns over the package's advisory `budget_tokens`, as a warning. Nothing is cut (see the rejected alternatives).
  - **Cache:** the cached share of input per turn and per run.
  - **Context use:** which package files were read (§2), injected (§3) or never read across the package's runs in the retention window.
- **Surfaces.**
  - API: `GET /v1/agent-contexts/runs`, `…/runs/{key}` (the timeline of turns, reads, needs, cost and outcome), `…/runs/{key}/turns/{n}`, and `…/runs/{key}:diff?against={other}`.
  - CLI: `gregale agent context runs list|show|diff`.
  - MCP: a read tool `gregale_get_context_run`.

### 6. Agents can say what they do not know

- **Asking.** An agent calls `gregale_context_need` (MCP), or `POST /v1/agent-contexts/runs/{key}/needs`, with `topic`, `question` and an optional `reason`.
- **Answering from the resolution.** Gregale first searches the run's resolution (§2) and returns the hits.
  - The need is recorded either way, marked `answered_by: search` or `open`.
- **Owner view.** Owners see open needs grouped by normalized topic, with counts across runs: `gregale agent context needs list|answer`.
- **Answering.** An answer is stored on the need and creates a **draft version** of a package the owner names. The answer goes into a file the owner names (§8).
  - It never goes live without a promote.
  - Version 1 has no specialist-agent routing; that follows missions.

### 7. Evaluations: replay, canaries, then suites

1. **Replay evaluation** (`POST /v1/agent-contexts/{name}/evaluations`) compares a candidate version with the live version, using real turns that had the live version injected.
   - Only whole captures are used: not truncated, and on an integration with capture on.
   - For each turn, outboundd swaps the injected block for the candidate's rendered pinned text and calls the same target.
   - The ADR-1431 judge compares the two answers, in random order. The same pass rule applies.
   - Calls settle under the `evaluation` caller.
   - **The limit, stated plainly:** only *injected* context can be replayed. What an agent pulled has already been read, and changing it would change the trajectory, which a single call cannot reproduce.
2. **Package canaries** (`PUT …/canary`) send 1–50% of new context runs to a candidate version.
   - Assignment is sticky per run. This applies to injection, and to `@live` reads and hosted runs.
   - A canary is judged on run outcomes (success rate), tokens per run and cost per run. It uses the prompt-canary thresholds plus `max_success_rate_drop`, and it rolls back on its own.
   - Success rate is judged only once each arm has `min_runs_with_outcome` runs that posted an outcome. Until then, the canary is judged on errors, tokens and cost alone, and its status says the outcomes are missing.
   - Outcome-based results follow the experiment-variant AI cost rows (ADR-20261215190241).
3. **Suite evaluations** (a later slice) run a list of tasks, each a prompt plus a check command, N trials per version.
   - Each trial runs in a fresh sandbox session forked from one checkpoint (ADR-20261122132055).
   - The report covers success rate, input tokens, cost and approvals asked.
   - Trials are billed as sandbox compute and capped by `AgentContextSuiteTrialsMax`.
   - Suites that start agent runs follow the `agents` capability and agent compute billing.

### 8. Corrections become proposed versions

- **Creating a proposal.** `POST /v1/agent-contexts/{name}/proposals {"run": key, "correction": text, "path"?, "draft_with"?}` creates a draft version: the live version plus an edit.
  - Without `draft_with`, the correction is appended to `path`, or to `instructions/corrections.md`.
  - With `draft_with` naming one of the account's AI integrations, Gregale asks that model to propose the edit as a unified diff against the live files. The call settles under the `evaluation` caller.
  - Either way the result is a draft: it is never live without a promote.
- **Evaluating it.** A proposal links to the runs that used the live version, so `evaluate` (§7.1) can run straight away. The draft can then be promoted, put in a canary or discarded.

### 9. Inheritance across agents

- **What a child gets.** When one hosted agent hands work to another (missions, once merged), the handoff may carry `context: {"include": [globs], "exclude": [globs]}`. The child's resolution is the parent's narrowed to those paths.
- **Bounds.** It can never be wider than the parent's resolution or the child's own grants.
- **Timing.** This is the last slice, after missions merge.

### 10. Capability, plans and limits

- **Capability.** `agent-contexts` is its own capability under Gregale Agents (owner decision). It starts internal, then preview.
- **Release without agent billing.** These slices bill only as AI gateway usage, API reads and object storage, and do not wait for agent compute billing:
  - packages;
  - HTTP and MCP pull;
  - injection;
  - the inspector;
  - needs, replay evaluations, canaries and proposals.
- **Tied to the `agents` capability.** The `/context` drive and suites that start agent runs follow `agents`, which stays internal until agent compute billing ships.
- **Plans.** Free has no AI gateway and no `agent-contexts`. Per-plan limits go in `pkg/api/limits.go`:

  | Limit | Hobby | Pro | Scale |
  |---|---|---|---|
  | `AgentContextPackagesMax` | 10 | 100 | 500 |
  | `AgentContextRunRetentionDays` | 7 | 30 | 90 |

  Hot-config overrides follow the usual operator path.
- **Platform flag.** `agent_contexts` is default off, under the `agents` parent flag for the hosted parts.

## Why

- **Context is what decides agent quality, and builders have no tools for it.** They cannot version it, compose it, see it per turn or measure a change. Gregale sees every model call and can do all four without an SDK.
- **Pull keeps builders in control and keeps prompt caching working.** Gregale builds no agent loop. Rewriting requests on its own initiative would surprise builders and break cached prefixes.
- **Injection serves builders who want zero code.** It is opt-in, labelled on every response, and always placed as a stable prefix, so it lowers cost instead of raising it.
- **Reuse beats a second pipeline.** Packages copy managed prompts' version model, and evaluations reuse the ADR-1431 judge. Captures, replay, canaries, forks and agent memory already exist.
- **One concept, not two.** ADR-20261027090019 already calls a context "declared, versioned intent attached to runs". Knowledge is one more kind of source, so this ADR amends it rather than adding a parallel product.
- **Own-loop builders are the larger market and are not blocked.** Everything outside the `/context` drive and agent-run suites ships without agent compute billing.

## Consequences

- **New tables:**
  - `agent_context_packages`, `agent_context_package_versions` and `agent_context_resolutions` are customer intent. They follow project environment clones the way managed prompts do.
  - `agent_context_runs`, `agent_context_turns`, `agent_context_reads`, `agent_context_needs`, `agent_context_evaluations` and `agent_context_proposals` are operational. They are not cloned.
- **outboundd:**
  - It gains request segmentation and a turn writer in the settle path.
  - It gains injection in the ADR-1435 rewrite step.
  - Its evaluation worker learns the context-swap replay.
  - The admission round-trip budget is unchanged.
- **Turn rows are the main storage cost.** A 40-turn run with 60 segments per turn is 2,400 rows. Segments are bounded per turn, runs by retention, and both are counted in the usage audit before beta.
- **Digests are derived from content.** They are keyed per account, never shown to other accounts, and removed with the run.
- **Content stays behind the capture opt-in.** With 1 MiB context-run captures, most agent turns are kept whole. Turns over 1 MiB, and calls past the daily count, show metadata only.
- **Replay evaluations need capture and injection.** A package delivered only by pull is measured by canaries and suites, not by replay.
- **The `/context` drive adds a third drive slot.** It must be proven on metal before the warm path is on, as ADR-20261027090019 §3 requires for its two slots.
- **Skills use the Agent Skills layout.** A package's `skills/` directory works unchanged in harnesses that load skills from disk.

## Rejected alternatives

- **Server-side lifecycle hooks** (`on("file.open")`, `on("test.failed")`) that change context mid-run. They need Gregale to own the agent loop, which it does not. Builders who own their loop already decide what to read; the inspector shows them what happened.
- **Enforcing token budgets in the gateway** by cutting or compacting conversations. Silently changing what the model sees is the worst failure for a builder. Budgets warn; compaction, if built, is an endpoint the builder calls.
- **Injection by default.** It breaks caller-written prompt caching, surprises builders, and makes the gateway a hidden author (owner decision: opt-in only).
- **Appending injected text after the caller's system prompt.** The caller's text would keep priority, but the shared, version-stable part would no longer be the prefix, so cache hits across callers would be lost (owner decision: prefix).
- **Embedding-based retrieval in version 1.** It needs an embedding service and per-version indexes. Keyword search plus an index the agent reads covers the first use, and agent memory made the same call. The Data API embeddings pipeline can serve it later.
- **A writable `/context`.** Concurrent writers and unreviewed changes would reach every agent. Writable state belongs in agent memory, and shared changes go through proposals and promotion.
- **A separate "Contexts" product, or managed prompts extended in place.** Owner decision: contexts belong to Gregale Agents. Prompts stay single-call recipes.
- **Cross-account grants or a public registry in version 1** (owner decision). A registry has a cold start and needs moderation. Private, organization-scoped packages are the product first.
- **Capture on by default for context runs** (owner decision). Capture stores redacted prompt text unencrypted (ADR-996), so customers keep opting in per integration.
- **virtiofs or 9p for `/context`.** The security rules forbid sharing host directories into guests (ADR-20261027090019).

## Slices

Each slice sits behind `agent_contexts` and the `agent-contexts` capability:

1. **Packages:**
   - tables, push, diff, live and rollback, resolution, storage and secret scan;
   - HTTP and MCP pull with read events;
   - CLI `gregale agent context`.
2. **Context runs and the inspector:**
   - the run header and outcome API;
   - hosted runs and sessions tagged automatically;
   - segmentation and turn rows, the timeline, diffs and warnings;
   - the CLI and MCP read tool.
3. **Opt-in injection:** the header and binding, prefix placement, the cache breakpoint and the response header.
4. **Needs and proposals:** search-first needs, the owner queue, draft versions, and `draft_with`.
5. **Replay evaluations and package canaries.**
6. **The `/context` drive:** needs ADR-20261027090019's drives built, and the metal proof of the third slot.
7. **Suite evaluations in forked sandboxes, and inheritance across handoffs:** follow `agents` billing and the merge of missions.

Slices 1 and 2 serve both first customers: own-loop builders through HTTP, MCP and the gateway, and hosted agents through the capability gateway.

## Amendment 1 (2026-12-19): slice 1 as built

Slice 1 (packages and pull) is on `feat/agent-context-packages-adr`. It differs from §1, §2 and §10 in these ways:

- **File bytes live in Postgres, not object storage.** `agent_context_blobs` is keyed by account and SHA-256, so a file shared by versions or packages is stored once. A version's files are rows in `agent_context_version_files`. Pruning and deletes remove bytes no version uses. A per-plan cap bounds the bytes an account stores: `AgentContextStoredBytesMax`, Hobby 64 MiB, Pro 512 MiB and Scale 2 GiB. Pushing past it answers `403 agent_context_quota_exceeded`. Object storage arrives with the `/context` drive (slice 6), which needs images built from the files anyway.
- **Scopes reuse the existing surfaces.** Reads take the read surface and writes the deploy-write surface, as managed prompts do. A separate `agent-contexts:read` scope can follow when agent keys need one.
- **Packages are account-owned for now.** Organization-owned packages (`/v1/orgs/{slug}/agent-contexts`) and dependency resolution across the organization come in a follow-up.
- **Secret scan.** Only provider-matched (high-severity) findings refuse a push. Entropy-only findings are kept and returned as `warnings`, because knowledge files often hold hashes and IDs.
- **Routes.** These routes are under `/v1/agent-contexts`:
  - `GET`, `GET /{name}` and `DELETE /{name}`;
  - `POST /{name}/versions` (a tar or tar.gz body, with `?live=` and `?note=`);
  - `GET /{name}/versions` and `GET /{name}/versions/{version|live}`;
  - `PUT /{name}/live`, `POST /{name}/rollback` and `GET /{name}/diff`;
  - `POST /{name}/versions/{v}/resolve`, `GET …/index`, `GET …/files/{path}` and `POST …/search`.

  `/v1/agent-context-resolutions/{id}` serves a recorded resolution, with the same `index`, `files` and `search`.
- **CLI.** `gregale agent context push|list|get|diff|resolve|render|read|search|promote|rollback|delete`. `list <name>` lists a package's versions. `render` prints INDEX.md.
- **MCP.** `gregale_context_index`, `gregale_context_read` and `gregale_context_search` are in the opt-in `sandbox` toolset, gated on `agent-contexts`.
- **Capability.** `agent-contexts` is internal, with parent `agents`. Its flag `agent_contexts` is generated and default off.

## Amendment 2 (2026-12-19): slice 2 as built

Slice 2 (context runs and the inspector) is on `feat/agent-context-packages-adr`. It differs from §4, §5 and §10 in these ways:

- **Hosted run keys.** A hosted agent run's key is `agent-run:<id>` and a disposable Run's is `run:<id>`, so neither can collide with a key a builder chose. A hosted call's identity wins over any `X-Gregale-Context-Run` header it sends. Sandbox sessions are not tagged yet: their AI calls reach the gateway as their app or Run, and they get a key when sessions carry their own identity to outboundd.
- **Which calls are turns.** Only customer AI integrations, and only generation calls the segmenter reads: OpenAI Chat and Responses, Anthropic Messages (and Bedrock invoke), Gemini and Converse. Embeddings, media, batch and cache-served calls are not turns. A call whose usage reads as an error is not recorded.
- **Gating.** outboundd records turns only while the `agent-contexts` capability (and its `agents` parent) is on for the account; it decides with `pkg/capflags` from its existing platform-flag watcher, and is listed as a consumer of the capability. While the capability is off the header is ignored, like every `X-Gregale-*` header, which is never forwarded. A malformed key answers `400 agent_context_run_invalid` before the provider is called.
- **Writes.** The turn is written once per call in the settle path, after the response and after the usage record, with a 2-second bound. A failure counts `outbound_ai_usage_record_events_total{event="context_turn_error"}` and never touches the call. Writes are per call, not batched; batching follows if the usage audit before beta shows the write rate needs it.
- **Read events.** HTTP index, file and search reads record events when they carry `X-Gregale-Context-Run`. A search event stores its query (at most 200 bytes) in the event's path. Recording never fails the read. The MCP read tools take an optional `run` argument that sends the header.
- **Routes.** Runs live under their own prefix, `/v1/agent-context-runs`, as resolutions do: `/v1/agent-contexts/runs/{key}` would overlap `/v1/agent-contexts/{name}/versions` in Go's router. The routes are `GET` (`?before=&limit=`), `GET /{key}`, `GET /{key}/turns/{n}`, `GET /{key}/diff?against={other}` (not `:diff`, which the router cannot match) and `POST /{key}/outcome`. Reads take the read surface and the outcome the deploy-write surface.
- **Hosted outcomes.** Hosted agent runs do not yet record `success` or `failure` from their exit status; the builder posts outcomes. This follows with agent compute billing. (Done in amendment 10.)
- **Retention.** apid sweeps every 10 minutes, `AgentContextRunSweepBatch` (500) runs per plan per batch, with skip-locked deletes, until a batch comes back short.
- **CLI.** `gregale agent context runs list|show|diff|outcome`; `show --turn N` prints one turn's segments.
- **MCP.** `gregale_get_context_run` (the run's timeline, or one turn with `turn`) joins the opt-in `sandbox` toolset, gated on `agent-contexts`.

## Amendment 3 (2026-12-19): slice 3 as built

Slice 3 (opt-in injection) is on `feat/agent-context-packages-adr`. It differs from §3 in these ways:

- **Bindings have their own table and route.** An app's AI binding opts in through `agent_context_bindings` (app, integration, package, version where 0 means live, `inject` = `pinned`). Its foreign key to `outbound_app_bindings` cascades, so removing AI from an app removes the opt-in. The guardrails `PUT` replaces every field, so the opt-in is not a guardrail field. The routes are `GET /v1/agent-context-bindings` (read surface), and `PUT` and `DELETE /v1/agent-context-bindings/{slug}/{integration}` (deploy-write surface). Binding checks the pinned size first, so an oversized resolution answers `422 agent_context_pinned_too_large`, and an unknown package or version `404 agent_context_not_found`. Deleting a package deletes its bindings; calls go on uninjected. Routes (`gregale.yaml` AI routes) naming `context` follow with route config.
- **Loading.** outboundd's resolver loads a binding's context with a LEFT JOIN in its existing per-call query, so there is no extra round trip. A rendered resolution is cached in outboundd for `AgentContextInjectCacheSeconds` (15 s, up to `AgentContextInjectCacheEntries`), so a promoted `live` version reaches calls within 15 seconds. A pinned `name@N` never changes.
- **Header wins.** A call's `X-Gregale-Agent-Context` header overrides its binding. A binding silently skips calls it cannot inject (embeddings, media, batch); only a header on them answers `400 agent_context_injection_unsupported`. Replays and platform-internal calls are never injected.
- **Gemini.** Gemini `generateContent` is injected too, as a new first `systemInstruction` part.
- **Segments.** On Anthropic, Converse and OpenAI Chat the inspector labels the injected block as segment kind `context`. Responses `instructions` and Gemini `systemInstruction` are one segment each, so there the injected text stays inside the system segment.
- **Breakpoint.** The injected block's breakpoint is added after ADR-1437 auto-caching, on Anthropic (and Bedrock and Vertex Claude) and Converse, which take explicit breakpoints. It counts in `outbound_ai_prompt_cache_marks_total` with mark `context`. OpenAI-style providers cache prefixes on their own, and the prefix placement is what keeps them cached.
- **Errors.** While `agent-contexts` is off a header answers `403 agent_contexts_unavailable` (unlike the run header, which is ignored, an injection header changes the request, so silently dropping it would hide a mistake). A malformed reference answers `400 agent_context_invalid`, a file removed since resolution `409 agent_context_file_gone`, and a store failure `503`. The provider is never called on any of them.
- **Runs.** An injected call's turn records an `inject` read event naming the resolution, so the inspector shows what reached the model.
- **CLI.** `gregale agent context bind <name>@<N|live> --app SLUG --integration ID|NAME`, `unbind --app --integration` and `bindings`.

## Amendment 4 (2026-12-19): slice 4 as built

Slice 4 (needs and proposals) is on `feat/agent-context-packages-adr`. It differs from §6 and §8 in these ways:

- **Recording a need.** The route is `POST /v1/agent-context-runs/{key}/needs`, under the runs prefix like the other run routes (amendment 2). It takes the read surface, because agents hold read keys and their reads already record events. A run records at most `AgentContextNeedsPerRunMax` (50) needs and an account holds at most `AgentContextOpenNeedsMax` (1,000) open ones; past either the route answers `429 agent_context_needs_limit`. A need for a run that does not exist yet creates the run, as a read does, and shows on the timeline as a `need` event.
- **Answered by search.** Only the topic is searched, not the question, against the run's pinned resolution. The need is `answered_by_search` when one file holds every topic word, and the hits (at most 5) come back either way. A run with no resolution yet records an open need.
- **Grouping.** Topics group by a normalized key: lowercase letters and digits, one space between words. `GET /v1/agent-context-needs?status=` lists groups (open by default, or `answered`, `answered_by_search`, `dismissed`, `all`) with counts, distinct runs and the three latest questions.
- **Answering.** `POST /v1/agent-context-needs/answer {topic, context, path, answer}` appends the answer as a `## <topic>` section to `path` (creating it) in a new version of the named package built from its live version. It never goes live; the CLI prints the promote command. Every open need of the topic is marked answered with the version and path. `POST /v1/agent-context-needs/dismiss {topic}` closes them without an answer. Answering into a package that does not exist yet is not supported in version 1.
- **Retention.** Needs are kept `AgentContextNeedRetentionDays` (90) days, swept with the runs. A need keeps its run key after the run is swept.
- **Proposals.** Proposals live in `agent_context_proposals` and are listed under the package: `POST` and `GET /v1/agent-contexts/{name}/proposals`, `GET …/{id}` (with the count and latest keys of the runs that used the base version), and `POST …/{id}/promote` and `…/{id}/discard`. A manual proposal appends `## Correction from run <key>` to the path and is `ready` at once. Promote makes the draft live and only works from `ready`; a promoted proposal cannot be discarded. A discarded proposal's draft version stays until pruning removes it.
- **`draft_with`.** The request names an AI integration ID and a `model` (required with it). The proposal waits as `drafting` (answered `202`), at most `AgentContextProposalsPendingMax` (20) per account. outboundd's worker, the same in-process pattern as route evaluations, leases the oldest one for 5 minutes, sends the correction and the live files (at most `AgentContextDraftInputMaxBytes`, 96 KiB) as an OpenAI chat request translated for the integration's provider under the `evaluation` caller, and stores the reply's diff. apid applies the diff every 3 seconds and pushes the draft version. The diff may edit and add files; deletions, renames, `context.yaml` and hunks whose context does not match fail the proposal with `agent_context_diff_invalid`, and the result passes the same checks as a push (secret scan, limits). A draft that no worker finishes in 30 minutes fails as `agent_context_draft_expired`. A reply larger than the gateway's 32 KiB capture of internal calls cannot be read and fails the draft.
- **CLI.** `gregale agent context needs [list|answer|dismiss]`, `propose <name> --correction … [--run] [--path] [--draft-with ID --model M]` (which waits for a draft unless `--no-wait`), and `proposals list|show|promote|discard`.
- **MCP.** `gregale_context_need` (run, topic, question, reason) joins the opt-in `sandbox` toolset, gated on `agent-contexts`. It is a write tool, so it is listed only on connections that allow writes.

## Amendment 5 (2026-12-20): slice 5 as built

Slice 5 (replay evaluations and package canaries) is on `feat/agent-context-packages-adr`. It differs from §7.1 and §7.2 in these ways:

- **Starting an evaluation.** `POST /v1/agent-contexts/{name}/evaluations {version | proposal, judge_integration, judge_model, sample_size?, max_loss_rate?}` (deploy-write surface) answers `202`. The candidate is a version number or a ready or promoted proposal, never the live version (`409 agent_context_candidate_is_live`), and its pinned text must fit injection (`422 agent_context_pinned_too_large`). The judge must be one of the account's AI integrations (`422 agent_context_judge_unavailable`). `sample_size` defaults to `AgentContextEvaluationSampleDefault` (20, at most 50) and `max_loss_rate` to the route evaluation's 20%. An account starts at most `AgentContextEvaluationsPerDay` (20) in 24 hours (`429 agent_context_evaluations_limit`). `GET …/evaluations` and `GET …/evaluations/{id}` (read surface) show the totals and each replayed turn's verdict and costs; finished evaluations are kept `AgentContextEvaluationRetentionDays` (30). An unfinished evaluation's candidate version, like an active canary's, is never pruned.
- **Which turns replay.** outboundd's worker reads the newest `AgentContextEvaluationTurnsScanned` (200) turns of runs whose resolution is the base version, joined to the gateway's request log by the turn's call ID: 2xx, sent by an app, and request and response captured whole. The capture is the gateway's existing one (32 KiB per body), so a turn whose injected request was larger is not replayable. The worker renders both versions' pinned text and replaces the base text, as it appears escaped in the captured JSON, with the candidate's; the rest of the body is unchanged byte for byte, and streaming is turned off. A turn whose body does not hold the base text exactly once (a context change, or a call that was not injected) is skipped and counted in `skipped`. The call goes to the turn's own integration and model under the `evaluation` caller; the judge, the random answer order, the pass rule and the judge-error cutoff are the route evaluation's. Error codes: `agent_context_evaluation_no_turns`, `…_version_gone`, `…_judge_unavailable`, `…_judge_failed` and `…_interrupted` (still running after 90 minutes).
- **Canary routes.** `PUT /v1/agent-contexts/{name}/canary {version, percent, max_success_rate_drop?, max_tokens_increase_percent?, max_cost_increase_percent?, min_runs?, min_runs_with_outcome?}` starts or replaces the package's canary (deploy-write); `GET` shows it with both arms; `DELETE` stops it. Defaults: success-rate drop 10 points, tokens and cost per run 25% over live, `min_runs` 50 and `min_runs_with_outcome` 20. A package has at most one active canary.
- **Assignment.** A run belongs to the candidate arm when a hash of the canary ID and the run key falls under `percent`. Nothing is stored per run, so every call and `@live` read of a run lands on the same arm, and a new canary reshuffles runs. It applies to `name@live` injection (header or binding; hosted agent runs and disposable Runs are keyed by their ID) and to `@live` reads that carry `X-Gregale-Context-Run`. A pinned `name@N`, and a call or read without a run, always get what they name. A run already in flight when a canary starts may move to the candidate on its next call; the inspector records that as a context change. outboundd reads the active canary with the render it caches, so a new or stopped canary reaches calls within `AgentContextInjectCacheSeconds`.
- **Judging.** apid judges active canaries every 30 seconds over runs created since the canary started, by their resolution's version. Tokens per run and cost per run are judged once each arm has `min_runs` runs; success rate (successes over runs with an outcome) once each has `min_runs_with_outcome`. Until then `outcomes_missing` is true. Error rate is not judged: a call that fails records no turn, so context runs cannot see it, and the gateway's own error metrics still cover it. A rollback sets `rolled_back` with the reason (`success_rate`, `tokens`, `cost`); there is no automatic promotion. Any change of the live version (promote, rollback, a push with `live`) ends the canary as `ended`. Arm results do not yet follow the experiment-variant AI cost rows (ADR-20261215190241); that waits for those rows to key on context runs.
- **CLI.** `gregale agent context evaluate <name> (--version N | --proposal ID) --judge ID --judge-model M` (waits for the result unless `--no-wait`), `evaluations list|show`, and `canary set|show|stop`.
- **MCP.** No new tools in this slice.

## Amendment 6 (2026-12-20): packages move under the context umbrella

Owner decision, 2026-12-20. ADR-20261027090019 names a different object an "agent context": a versioned code-and-dependencies drive that an agent run mounts. Both features shipping as `gregale agent context` would give one noun two meanings. The drive object takes the name, and the text bundles of this ADR become its packages:

- **Routes.** Package routes move from `/v1/agent-contexts` to `/v1/agent-context-packages` (versions, files, index, search, promote, rollback, proposals, evaluations, canary). `/v1/agent-contexts/{name}` is left for the drive contexts of ADR-20261027090019. Runs, bindings, resolutions and needs keep their own prefixes (`/v1/agent-context-runs`, `…-bindings`, `…-resolutions`, `…-needs`), because they belong to the umbrella and not to one package.
- **CLI.** The package lifecycle moves one level down: `gregale agent context package push|list|get|diff|resolve|render|read|search|promote|rollback|rm|propose|proposals|evaluate|evaluations|canary`. `gregale agent context runs|bind|unbind|bindings|needs` stay where they are. `gregale agent context create|list|get|rm|build|versions` will manage drive contexts.
- **Unchanged.** The capability `agent-contexts`, its flag, the MCP tool names (`gregale_context_index`, `…_read`, `…_search`, `…_need`, `gregale_get_context_run`), the tables, the `X-Gregale-Context` and `X-Gregale-Context-Run` headers and the `name@version` reference syntax. Nothing had been released, so there is no compatibility alias.
- **Earlier amendments.** Routes and commands in amendments 1–5 read with this mapping applied.

## Amendment 7 (2026-12-21): slice 6 as built, the `/context` drive

Slice 6 is on the same branch, on top of ADR-20261027090019's drives (its amendments 1–3). It covers agent runs only, on cold boot.

- **What goes in.** A context's `package` sources (ADR-20261027090019 amendment 1) are already pinned to a package version when a context version is resolved. builderd now builds a third image from them, the package image. It resolves each pinned package with what it requires, writes every file, and adds a generated `INDEX.md` with the same content as the index tool. A file a package ships as `INDEX.md` at its root is replaced by the generated one on the drive; it stays readable over HTTP and MCP.
- **Layout.** One package source sits at the image root. Several sit under their source names, each with its own `INDEX.md`, and a top `INDEX.md` lists them. This is the rule git sources follow in the source image.
- **Requires at `@live`.** A pinned package's own `requires` may name `dep@live`. That is resolved when the image is built, not when the context version is pinned, and a context version's digest does not cover it. A moved dependency reaches the drive only through a new context version, so pin dependencies to exact versions where that matters.
- **Who reads what.** builderd reads package versions and file bytes from Postgres through a read-only path and records no resolution. Resolution rows remain apid's. builderd writes `agent_context_versions.pkg_image_key` and `pkg_bytes`, and `agent_context_images` rows of kind `pkg`, as it does for the other two images.
- **Build rules.** The image is assembled like the others: `mkfs.ext4 -d`, the ownership pass, the ADR-101 secret scan (`agent_context_secret_found`), and reuse per account. The reuse key covers each source's place and its resolution digest. Source, dependency and package images together stay under `AgentContextImageMaxMB`. A package version that no longer resolves or whose bytes were pruned fails the version as `agent_context_package_unresolved`. Paths the image cannot name (a double quote, a backslash or a control character) are left out and logged.
- **Attach.** agentd sends the key as `AgentRunStart.context_pkg_key`; schedd forwards it as `RunAgentStart.context_pkg_key`. Both accept only `agent-contexts/<account>/images/pkg/<64 hex>.ext4`, and only with the guest request's `context.packages` set. vmmd attaches it read-only as `context-pkg`, the last drive: drive 5 after a dependency image, drive 4 without one. It needs the source image, which every context version has (empty when the context names no repository).
- **Guest.** guest-init mounts it at `/context`, read-only, `nosuid`, `nodev`, `noexec`, with `noload`, and writes nothing there. A failed mount fails the run with the guest failure code `context`.
- **Switch.** No new switch. The drive follows `FAAS_AGENTD_RUN_CONTEXTS` (ADR-20261027090019 amendment 3) and the same ordering: the runtime release that carries this guest-init goes out before the switch is on.
- **Version view.** `GET /v1/agent-contexts/{name}/versions` shows `packages_image_bytes` when a version has the image.
- **Not built.**
  - Warm restore. The header's amendment of ADR-20261027090015 (three empty context slots in preset snapshots) is not built; a run with a context cold boots.
  - Sandbox sessions.
  - Object storage for package file bytes. Amendment 1 expected it to arrive with this slice; the bytes stay in Postgres and only the built image is in the artifact store.
  - Read events for the drive. As §2 says, reads of a block device are not observed.
  - Acceptance on the native KVM host. `TestMetalAgentRunContext` covers `/context` with and without a dependency image: readable, not writable, mounted `ro,nosuid,nodev,noexec`, image bytes unchanged. It passed on 2026-12-21 on the nested-KVM EC2 test box (Firecracker 1.10.0, guest kernel 6.1.155) at commit `1c2046acd285`, with leakcheck clean before and after. Nested virtualization is not an acceptance environment; §Consequences' proof still needs the same run on the native host before the drive is used.

## Amendment 8 (2026-12-21): suite evaluations, as designed and the part built

Slice 7a builds §7.3 on the same branch, in three parts. The owner decided three points on 2026-12-21: a suite can run the builder's own command or a hosted agent; a trial gets the context as files plus environment variables; each trial is a new session from a sandbox checkpoint the builder names.

- **Request.** `POST /v1/agent-context-packages/{name}/suites` takes the candidate (`version` or `proposal`), exactly one of `run` (an argv) or `agent` (a hosted agent's name), `checkpoint` with `run` (refused with `agent`, whose trials are agent runs), `tasks` (each `name`, `prompt` and an optional `check` argv), and optionally `trials`, `timeout_seconds` and `max_success_rate_drop`. It answers 202. `GET …/suites` lists, `GET …/suites/{id}` shows the trials and both arms' totals, `DELETE …/suites/{id}` cancels. Scopes and MFA are those of replay evaluations.
- **Trials.** Every task runs `trials` times for the live version and `trials` times for the candidate. Trial rows are written with the suite, alternating arms, so a suite stopped part-way has run both about equally. The base version is the live version when the suite is created; a later promote does not change a running suite.
- **A trial with a run command.** apid starts one ephemeral session from the checkpoint, writes the resolved package files and the generated `INDEX.md` under the workspace at `.gregale/context`, and runs the command with `GREGALE_CONTEXT_DIR` (that directory), `GREGALE_CONTEXT` (`name@N`), `GREGALE_CONTEXT_RUN` (the trial's run key) and `GREGALE_TASK_PROMPT`. Then it runs the task's `check` in the same session and closes the session. `/context` is a symlink to the directory where the session's user can create it; `GREGALE_CONTEXT_DIR` is the contract, because a session has no `/context` drive (amendment 7).
- **Outcome of a trial.** `passed` when `check` exits 0, or when the task has no `check` and the run command exits 0. `failed` when the deciding command exits non-zero or the run command times out. `error` when the platform could not run it (no session, delivery failed, the session ended); errors are left out of the success rate.
- **Verdict.** The suite is `done` with `pass` true when both arms have trials that passed or failed and the candidate's success rate is not more than `max_success_rate_drop` percentage points (default 0) below live's. A suite whose arm has no such trial is `failed` with `agent_context_suite_no_results`.
- **Tokens and cost.** A trial shows the input tokens and cost of its context run. They exist when the runner's model calls go through the Gregale AI gateway with `GREGALE_CONTEXT_RUN` as the run key; otherwise they are zero. They are shown, not judged, in this version. §7.3's "approvals asked" is not reported: a command trial has no approvals, and it arrives with the hosted-agent runner.
- **Limits** (`pkg/api/limits.go`): `AgentContextSuiteTasksMax` 20, `AgentContextSuiteTrialsDefault` 3, `AgentContextSuiteTrialsPerTaskMax` 10, `AgentContextSuiteTrialsMax` 100 trials per suite over both arms, `AgentContextSuitesPerDay` 5 per account, timeout default 600 s and at most 1,800 s per command, prompt at most 16 KiB, `AgentContextSuiteConcurrentTrials` 2 per suite, retention 30 days. Sessions are admitted and billed as any session from a checkpoint, under the plan's sandbox limits; a trial that cannot be admitted ends as `error`.
- **Where it sits.** Command suites need sandbox checkpoints: the platform switch and the account's `sandbox-checkpoints` capability, checked when the suite is created. apid writes `agent_context_suites` and `agent_context_suite_trials`; nothing else reads them.
- **A hosted agent (`agent`).** Follows the `agents` capability and agent compute billing (§7.3), checked when the suite is created. The owner chose on 2026-12-21 that a trial's `/context` drive holds only its arm's package version. The worker makes one context per arm, named `suite-<first 8 of the suite ID>-live` or `-cand`, with one `package` source pinned to the arm's version and `refresh: manual`; agentd and builderd build it as any context (ADR-20261027090019 amendments 1–3, amendment 7 here), and it needs `FAAS_BUILDER_AGENT_CONTEXTS` and `FAAS_AGENTD_RUN_CONTEXTS`. These contexts show in `GET /v1/agent-contexts` while the suite runs, are not counted against `AgentContextsMax`, and are deleted when the suite ends. A trial is an agent run of the named agent with the task's prompt, `context: <arm context>@<version>` and the trial's run key as its dedupe key, admitted under the plan's run limits. It passes when the run succeeds; it fails when the run fails, times out or runs out of memory; a run cancelled by someone else is an error. `check` is refused with `agent`. A cancelled suite cancels its trials' runs. A trial that ends as an error after its run started leaves the run to finish on its own.
- **Built (parts 1–3).** The tables, limits, API, client and `gregale agent context package suite run|list|show|cancel`, and the worker. Every apid runs the worker where sessions can start from checkpoints; a trial is leased (`AgentContextSuiteLeaseSeconds`) and each step is recorded, so another apid resumes a trial whose worker stopped. A command is marked as dispatching before it is sent: a worker that stops in between ends the trial as `error` rather than run the command twice. A failed run command fails the trial without running its check. A cancelled suite closes its trials' sessions before it ends. Command output is not kept. The trial sessions are started by the worker, so they record no API key and the key's budget gate (ADR-20261209153953 §4) is checked only when the suite is created. Where the agent API is not configured, or the account lacks hosted agents, `agent` answers 422 `agent_context_suite_agent_unavailable`.
- **Not built yet.** Approvals asked per trial (§7.3) are not reported.

## Amendment 9 (2026-12-21): review fixes

The owner decided on 2026-12-21, after a code review of the branch:

- **A binding never stops an app's AI calls.** When a call carries only its app's binding (no `X-Gregale-Agent-Context`) and the context cannot be served (the `agent-contexts` capability is off for the account, the gateway has no package store, the package or a pinned file is gone, or the body has no place for a system block), outboundd sends the call unchanged and logs a warning with the code. A call that names a context in the header is still refused as §3 says.
- **A stale proposal is not promoted.** Promoting a proposal requires the package's live version to still be the proposal's base version. Otherwise it answers `409 agent_context_proposal_stale`, because promoting would drop changes made live since the draft. The owner drafts a new proposal from the current live version.
- **An override needs the root's own file.** A path that two dependencies supply and the root lists under `overrides` without a file of its own fails the resolution as `agent_context_path_conflict` instead of disappearing.
- **Pushing the latest bundle again with live makes it live.** It still answers `created: false`.
- **Suite contexts have a reserved prefix.** Customer contexts cannot be named `suite-…` (`agent_context_invalid_name`), so a suite never takes over or deletes a context the customer made. An arm context's name carries the whole suite ID (`suite-<suite id>-live` or `-cand`), and suite contexts are left out of the `AgentContextsMax` count.
- **A replica claims only trials it can run.** An apid claims command trials only where sessions can start from checkpoints, and hosted-agent trials only where the agent API is configured; another apid takes the rest.
- **Hosted-agent suites follow `agent_run_contexts`.** Creating a suite with `agent` answers `422 agent_context_suite_agent_unavailable` while that platform flag is off for the account (ADR-20261027090019 amendment 5).
- **Pruning keeps versions in use.** Beyond live, previous live and the newest `AgentContextVersionsMax`, pruning keeps both sides of an active canary and of an unfinished evaluation or suite, and any version an app binding pins.
- **A canary candidate that cannot be rendered serves live.** A run on the candidate's arm gets the live version, and outboundd logs the candidate's failure, instead of the call failing.
- **A suite trial's session is labelled.** The worker starts it with the label `gregale-suite-trial=<run key>` and adopts an open session with that label, so a worker that stopped before recording the session's ID never starts a second one. A start refused with 429 (concurrent sessions, the queue) or a 5xx is tried again later.
- **A run's claim is read in the claim's transaction.** A failed read rolls the lease back, so the run is claimed again at once rather than after the lease expires.
- **Globs match in linear time.** `pinned` and `overrides` globs are matched segment by segment in O(glob × path), so a manifest full of `**` cannot stall a resolution.
- **Suite trials wait out passing problems.** A command trial whose session is briefly unavailable before its command is sent is tried again, not ended as `error`. A hosted-agent trial over `AgentRunQueuedPerAccount` or `AgentRunsPerDay` waits and tries again; the other run limits end it as `error`.

## Amendment 10 (2026-12-23): adoption

The owner asked on 2026-12-23 for the four steps that make packages easy to start using. They add no new way to store or serve a package.

- **Import.** `gregale agent package init` turns a repository's agent instructions into a package directory: `AGENTS.md`, `CLAUDE.md` and `GEMINI.md`, Cursor, Claude and Copilot rules, and skills folders. A file an agent loads into every conversation from the repository root goes to `instructions/`; one that applies to part of the tree goes to `knowledge/`. It never reads other hidden directories, changes none of the sources, sends nothing, and prints what it left out and why. A root file's `@path` imports are pinned with it, whatever their type, five levels deep and at most `AgentContextImportRefsMax`. Leading dots are dropped from the target path, because a push leaves hidden files out; a hidden file inside a skill is left out and reported. Two skill folders with one name are the same skill only if their `SKILL.md` is identical; otherwise the first is taken and the other left out. `--force` names files it did not write and never deletes them.
- **Git sync.** A package can follow a branch: `PUT`, `GET` and `DELETE /v1/agent-context-packages/{name}/git`, and `POST …/git/sync`.
  - **The repository is the source of truth.** A push to the branch that changes the package's files stores a version, noted `<repository>@<commit>`. It is a draft unless the source says `live`; the first version is live as always. Versions pushed another way are kept. A sync that reads the same package as the last sync stores and promotes nothing, so it does not undo a promotion or a rollback, or end a canary. Declaring a source again keeps what it synced, unless its repository, branch or path changes or `live` is turned on. The push checks in its own transaction that the source is unchanged and the lease is still held, so disconnecting, re-pointing or deleting a package during a sync leaves nothing behind.
  - **What is read.** A directory with a `context.yaml` is the package. Any other has its agent instructions imported, as `init` does, so `AGENTS.md` can stay the only copy. The archive is read once for the instruction files and again for each level of files they import or link to, so the number of other documents in the repository does not matter. The source row keeps the imported paths (`synced_reads`), because a change to one of them changes the package. A `context.yaml` that is a link is refused.
  - **Pull requests.** One that changes the package gets one comment, updated in place, with the changed files and the token difference, or the reason merging would store nothing. A pull request never stores a version. Pull requests from forks, and into other branches, are skipped. File names from the pull request are shown as code, so they cannot format the comment or mention anyone. A package that was already broken in the same way at the merge base gets no comment. GitHub's comparison is incomplete for a pull request with 100 or more commits; then githubd's `GetMergeBase` names the merge base, and the packages at both ends are compared without a list of paths. An older githubd answers `Unimplemented`, and the sync is tried again and then fails as before. The worker reads the pull request's current head, so a retried delivery cannot put an older commit back in the comment.
  - **Ownership.** apid owns both tables' rows. githubd only requests a sync from a webhook delivery, before it looks for an app, because the repository needs none. githubd's rename handling moves the source to the repository's new name, in the transaction that moves the apps and projects. When an installation is removed or loses the repository, githubd marks the branch's sync failed. A new installation of the same account that has the repository takes the source over, at its first delivery or at githubd's periodic installation sync. An apid worker claims the request under a lease, reads the repository through githubd's existing calls and unpacks the archive inside a temporary directory it cannot leave. A request that arrives while a sync runs is not lost, and a branch sync always reads the branch's current head, so deliveries may arrive late or out of order.
  - **Bounds.** `AgentContextGit*` in `pkg/api/limits.go`, plus the plan's checkout and package limits. A sync fails for good on a problem the owner must fix, and is tried again up to `AgentContextGitSyncAttemptsMax` times otherwise.
- **SDK helpers.** `agentContext()` in `@gregale/sdk-node/preview` and `agent_context()` in `gregale.preview` give an agent with its own loop the gateway headers, the read, search and need calls as ready tools, and `outcome()`. The guide is `docs/agent-context-packages.md`.
- **Hosted agents get a binding.** `PUT` and `DELETE /v1/agent-context-agent-bindings/{agent}` name the package that every model call of the agent's runs gets, as §3's binding does for an app. `GET /v1/agent-context-bindings` lists both kinds.
  - **It belongs to the agent, not a version**, so an agent whose versions Gregale manages, such as the issue explainer of ADR-20261223090000, keeps the customer's package when Gregale changes its prompt. A deleted agent's binding no longer holds its version. The package adds text only. It gives the run no tool and no network access.
  - **outboundd reads it with the run's authorization**, so it needs no second lookup. A package that cannot be served never stops the run's calls (amendment 9).
  - **A suite evaluation's trial run does not get it.** The trial has its arm's version on the `/context` drive, and the agent's own package would put one version in both arms.
- **Hosted outcomes.** This replaces amendment 2's "Hosted outcomes" gap. apid gives the context run of a finished agent run its outcome: `succeeded` is `success`, `cancelled` is `abandoned`, and `failed`, `timed_out` and `out_of_memory` are `failure`. It does so just before each canary pass. An outcome already recorded stays, and the builder can still overwrite it.
- **Outcome of an unrecorded run.** The gateway records a run from a call that worked, so a run whose first call failed did not exist and `outcome()` answered 404. Posting an outcome now makes the run, except under a key the platform gives its own runs. Such a run has no resolution, so it is listed but counts in no canary arm.
- **Gregale's own use.** Gregale's agents run on packages through the same binding a customer uses, with no private path. The steps are in `docs/runbooks/AgentsDogfood.md`.
- **Not in this amendment.** `refresh: push` of a code drive was still stored and not acted on; ADR-20261027090019 amendment 6 builds it.

## Amendment 11 (2026-12-25): checks on pull requests

The owner decided on 2026-12-25 that a pull request which changes a package can be checked before it is merged: opt-in per package, with a suite and a spending limit, then automatic on every push.

- **Settings.** `PUT`, `GET` and `DELETE /v1/agent-context-packages/{name}/git/checks` on a package that follows a branch: `{"suite", "max_cost_millicents"}`. The suite is §7.3's request without `version` and `proposal`. It is the owner's setting and is never read from the pull request, whose author could otherwise choose the command. `GET …/checks/{id}` shows a check with its trials. CLI: `gregale agent package git checks set|show|off`.
- **What runs.** The sync that writes amendment 10's comment also requests the check, for the package at the merge base and the one at the pull request's head. The suite needs stored versions, and a pull request never stores one, so apid puts both into a scratch package as versions 1 and 2 (`agent_context_packages.check_of` names the real one). A scratch package is left out of lists and of the plan's package count, and is deleted when its suite has ended. Its bytes count toward the plan's storage while it exists. A hosted agent's trial sees the files under the package's real name.
- **One check at a time.** A pull request has at most one running check per package. A commit with another package, or new settings, cancels it; one with the same package and settings takes over the running suite, or gets the earlier verdict, without a new run. Closing the pull request, turning checks off, and disconnecting, re-pointing or deleting the package cancel it too. githubd forwards a closed pull request only when a check runs for it. One whose base branch changes keeps its check until its next push.
- **Conclusions.** `success` and `failure` are the suite's verdict; an invalid package is a `failure`. No verdict is `neutral`, which GitHub does not count against merging: nothing to compare with, no change left, a limit reached, or trials that could not run. A cancelled check is `cancelled`.
- **Limits.** `AgentContextChecksPerDay` 20 suites per account, apart from `AgentContextSuitesPerDay`. `max_cost_millicents` bounds the model cost of all checks of one pull request, by default $2. apid adds up the trials' context runs every few seconds and stops the suite at the limit, so calls already under way can go over it. Calls that do not go through the AI gateway are not known and not counted. Sandbox time is bounded by trials × timeout.
- **Delivery.** apid writes `agent_context_checks`; githubd sends each new state as the GitHub check `Gregale / context <name>` and writes only the delivery columns. A check on a public repository is public, so its text holds numbers and the package's name, never a task, prompt or output.
- **Forks** get none, as they get no comment.
- **Not in this amendment.** GitHub's Re-run button does nothing. A pull request that does not change the package has no check, so it cannot be a required one.

## Amendment 12 (2026-12-25): proposals as pull requests

For a package that follows a branch, the repository is the source of truth (amendment 10), so a promoted proposal lasts only until the next push. The owner asked on 2026-12-25 for proposals and answers to open a pull request instead, with the pull request writer that agent runs have (ADR-20261224190100). Amendment 11 is checks on pull requests, on a branch of its own.

- **Request.** `POST /v1/agent-context-packages/{name}/proposals/{id}/pull-request`, with the scopes and MFA of promote. Nothing opens one by itself. A `ready` proposal can have one, and so can a `promoted` one, whose change is not in the repository either. It answers with the proposal and its `pull_request`; asking again returns the same one. githubd finds an open or closed pull request by its branch, `gregale/agent/context-<proposal id>`, so a request that was cut off does not make two.
- **Answers are proposals.** Answering a need also records a `ready` proposal that holds the draft version, and the answer names it.
- **The changes go into the repository's own files.** apid reads the package from the branch's current head as a sync does, and compares each file the draft changed with the proposal's base version. If one differs, the request is refused with `agent_context_proposal_stale`, for amendment 9's reason. Files that changed elsewhere do not matter. A change the branch already has is left out, and a proposal with nothing left answers `agent_context_proposal_applied`.
- **Imported packages.** The importer copies files unchanged, so a changed file goes back to the file it came from, behind any link. A new file under `instructions/` is added to the end of the main agent file, because an import finds files by name. When the proposal's base version has that file and the branch does not, because an earlier proposal was promoted, only the text added to it goes there. Text the main file has already is left out. Files with the same content, which an import takes once, change together. Any other new file is refused with `agent_context_pull_request_unmapped`.
- **githubd.** `OpenAgentPullRequest` takes a `base_branch`, used when the target has no number. An older githubd ignores it and uses the default branch, so githubd is released with or before apid. Its rules hold: no GitHub Actions workflows, a new branch only, and no agent runs on top of the pull request.
- **Limit.** Each request downloads the repository, so an apid serves `AgentContextPullRequestsMax` 4 at a time and one of each account. More get `429 agent_context_pull_requests_busy`.
- **Text.** The commit message is fixed, because "fixes #1" in a correction would close an issue. The correction is in the body as a code block, so it cannot mention anyone or format the page.
- **After the merge** the package's sync stores the version, live only if the source says `live`. The proposal's status does not change.
- **Stored.** `pull_request_number` and `pull_request_url` on `agent_context_proposals`, written by apid.

## Amendment 13 (2026-12-26): search by meaning

§2 chose keyword search without embeddings. An agent that asks for "money back" does not find a page that says "refund", and then records a need that the package already answers. The owner decided on 2026-12-25: a package opts in, the embeddings come from the customer's own AI integration, and keyword search stays the default and the fallback.

- **Opt-in.** `PUT`, `GET` and `DELETE /v1/agent-context-packages/{name}/semantic-search` name an OpenAI or Gemini integration of the account and an embedding model. Turning it on sends the package's files, and every search of it, to that provider. Deleting the integration turns it off. The setting belongs to the package a search names, and covers the packages that one requires.
- **Who does what.** apid writes the setting and asks for vectors in `agent_context_embeddings`. outboundd claims them, because only it may call a customer's integration, and calls it in process under the caller `context_search`, so caps, guardrails and accounting apply. `pg_notify` wakes it; its poll is the fallback. Files and queries have separate workers, so indexing never holds up a search. An account has at most one worker of each kind in an outboundd, so a provider that answers slowly holds up its own account only.
- **Vectors.** A file is split at headings into chunks of about 1,500 bytes. A vector is kept as one signed byte per dimension, which is a quarter of the size and does not change the ranking noticeably. It is keyed by integration, model and the text's digest, so a new version embeds only its changed files, and packages share. Turning it on indexes the live version. Any other version is indexed when it is first searched.
- **A search** finds keyword lines as before and the chunks nearest to the query, and merges both by reciprocal rank. Similarities of different models are not comparable, so no threshold is applied. Instead a search adds at most the `AgentContextSearchSemanticHitsMax` 10 nearest chunks, and a hit carries its `similarity`. `mode: keyword` leaves meaning out. The answer's `mode` says how it ran, and `indexing` that some files had no vector yet.
- **It never fails a search.** A query waits at most `AgentContextEmbedQueryWaitMS` for its vector. Without one, keywords answer.
- **Privacy.** A query's text is removed once it is embedded; its digest and vector stay for 7 days after their last use, a file's vector for 30.
- **Failures.** A text is tried three times, alone after the first, so one that a provider refuses does not hold back others. A failed call costs a try only of the texts in it: those embedded before are kept, and the rest wait. A failed file is asked for again after an hour or when the setting is written again.
- **Not included.** Recording a need still searches by keyword (§6), because "answered by search" needs every term and a similarity cannot say that. There is no vector index in Postgres: at most 4 MiB of text is embedded per resolution, and apid compares all of it.

## Amendment 14 (2026-12-30): usage of a package

The inspector (§5) explains one run. The owner of a package asks another question: which of its files help, and which only cost tokens. `GET /v1/agent-context-packages/{name}/usage?version=&days=` answers it from what runs already record. There is no new table.

- **One version at a time**, the live one by default, so a file's size is exact. A run counts for the version it first saw. The version has several resolutions once a dependency it follows moved, and a file's `runs` counts only the runs whose resolution had it.
- **Used** means read, or injected. An inject event without a path names a resolution, and every pinned file of it was sent. A rule for some tasks (amendment 16) has an event of its own when it joins a run, so it counts only in the runs that got it, for the call it joined and every injected call of the run after that. That is an estimate: a run whose conversations share a key may have calls without the rule. `tokens_sent` is the file's estimated tokens times the injected calls, whether the provider cached them or not.
- **Success with and without a file** compares the runs that used it with the runs that had it and did not. Runs without an outcome are left out (§4). It is a correlation: a file that agents open only for hard tasks looks bad.
- **Findings** need `AgentContextUsageFindingRunsMin` 20 runs: `unused`; `pin` for a file outside `rules/` that at least 80 % of runs read themselves; `large` for an injected file of 2,000 tokens or more.
- **Unanswered** are the open needs (§6) of the same runs. Search text is not stored (§5), so a search that found nothing shows only when the agent recorded a need.
- **Bounds.** The window is at most the plan's run retention. The newest `AgentContextUsageRunsMax` 1,000 runs count, and the answer says when it reached that.
- **Not seen.** Reads from a `/context` drive are plain file reads in the guest and leave no event, so runs that use a drive make its files look unused. The CLI says so below the files.

## Amendment 15 (2026-12-30): suggested fixes

§8 turns a correction into a draft, but somebody has to notice the failure and write the correction. The owner decided on 2026-12-30: on request, a model reads the evidence and suggests the corrections, the customer sees the cost first and pays with an AI integration of their own, and a person always approves.

- **Request.** `POST /v1/agent-context-packages/{name}/suggestions` names an integration and a model. With `dry_run` it answers with what would be read and the most it should cost, and stores nothing. A package has one unfinished request, an account `AgentContextSuggestionsPerDay` 10 in 24 hours. `GET …/suggestions/{id}` returns the fixes.
- **Evidence** is the text runs already leave behind: the notes of failed runs of the live version (for a hosted agent, the run's outcome message), and the open needs (§6) of the package's runs. A failed run without a reason is counted and not sent. Prompts and answers are not sent. apid stores the evidence with the request, so the model sees what was counted, and removes it when the request ends.
- **Fixes.** One call groups the evidence and suggests at most five corrections. It cites evidence by label, and a fix that cites none is dropped, because nobody could judge it. outboundd makes the call, since only it may use a customer's integration.
- **Drafts.** Each fix becomes a proposal with `draft_with`, so the existing worker drafts the diff and the same rules apply. Nothing is promoted.
- **Test.** A ready fix is replayed on past calls of the live version (§7.1), those of its own runs first, with the same model as judge. That needs captured calls. It is skipped when the change is neither in a pinned file nor in a rule for some tasks (amendment 16), because both calls would be the same. A changed rule makes a difference only on the calls it matches. It is also skipped when the live version changed first, because such a fix cannot be accepted, and when the package cannot be resolved. Automatic tests stop at 10 of the account's 20 evaluations in 24 hours and leave the rest to the customer.
- **Several fixes.** Each is drafted from the live version, so accepting one makes the others stale. `POST …/proposals/{id}/redraft` drafts one again on the new live version for one more call. It also retries a failed draft.
- **After promotion** the questions a fix was about count as answered, for the runs of this package only. The failures belong to the old version and are not read again.
- **Cost estimate.** It is an upper bound from the size of the files and evidence, the output limits, and the largest captured calls, assuming that a replayed call answers at about the same length. An answer that cannot be stored fails the request and is not asked for again; only a worker that stops in the middle repeats a call. It is not shown in money for a model without a known price.

## Amendment 16 (2026-12-30): rules that apply to some tasks

Every file under `instructions/` is in every call, so a package either pays for rules a task does not need or leaves them in `knowledge/`, where an agent must think of reading them. The owner decided on 2026-12-30: a rule joins the calls it applies to, by file names and words always and by meaning for a package with search by meaning (amendment 13), and one line names each rule that did not match.

- **A rule** is a file under `rules/` whose header says when it applies: `paths` (also Cursor's `globs` and Copilot's `applyTo`), `words`, `description`. Any one that matches is enough. A path that starts with `!` excludes files. A file there without such a header stays read on demand, and the push says so. Pinned files stay pinned. There is no manifest key.
- **Matched against** the text users wrote and, for paths, also the arguments of the model's tool calls. System prompts and tool results do not count: a directory listing names every file. Nor does text that Claude Code and Codex are known to put into user messages, such as system reminders and `AGENTS.md`. A path matches a glob from any directory on, because agents use absolute paths too. This needs no state: a conversation only grows, so a rule that joined stays until the caller cuts the conversation.
- **Stored responses.** An OpenAI Responses call with `previous_response_id` or `conversation` does not hold the conversation, and the provider does not carry `instructions` over. For a call with a run key the gateway process remembers the rules of the run and its task (redacted, 1,000 bytes), and adds those rules again in their order. Conversations that share a run key share these rules. Without a run key, or after a restart, only the new input decides.
- **By meaning**, a rule with a `description` joins when its text is among the 3 chunks of the package nearest to the run's first user message. As in amendment 13 there is no threshold. That message goes to the package's embedding integration, its first 1,000 bytes, redacted, and not at all when the integration's content policy blocks it. A call waits for the vector as a search does, and goes on without it; a rule found later joins behind the others. Each run remembers its own places, in the gateway process; after a restart a rule found by meaning comes first. The lookup is made before the call is admitted, because its text counts in the reservation, so a call that is then refused has still paid for one embedding of its task, within the limits of the embedding integration.
- **Two blocks.** The first holds the pinned files and one line for every rule, matched or not, and is the same for all calls of a version, so it stays a cached prefix. The rules that matched are a second block after it, in the order the conversation first called for them, so one that joins later neither moves nor displaces another. The owner asked for a line per unmatched rule; leaving out the matched ones would change the first block. When a rule joins, the provider reads what follows the first block without its cache once.
- **Recorded.** The first call of a run that gets a rule writes an `inject` event with its path. A rule that never joined is listed as unread.
- **Replays** (§7.1) match the candidate's rules against the captured conversation. One that the base version added by meaning stays if its description did not change, because a replay asks for no vectors.
- **Import.** Rules of Claude Code, Cursor and Copilot that name paths or a description go to `rules/` instead of `knowledge/rules/`. Those of a subdirectory stay in `knowledge/rules/`, because their header does not name it. A package that follows a branch gets that with its next version.
- **Bounds.** At most 100 rules of 32 KB each and 256 KB together per resolution; the others are read on demand. A call gets at most 64 KB of them besides the 128 KB of pinned text. Rules of a package and those it requires count together, and the list says how many were left out. Matching looks at 2,000 file names each of users and tool calls and does a fixed amount of work, so the load of the gateway does not decide which rules a call gets. The work counts the lengths of glob and path. A glob has at most 512 characters, and expanding a header's braces takes at most 256 steps; a push says when conditions are left out. The gateway keeps at most 64 MB of rendered versions and the rules of 8,192 runs. A process compares the vectors of at most 4 packages at once.

## Amendment 18 (2027-01-02): saved tests

A replay (§7.1) compares single calls and a suite (§7.3) needs someone to write and start it, so a mistake that was fixed once could come back unseen. The owner decided on 2027-01-02: tests come from real failures and a person reviews each; a hosted agent is tested with its own test cases; they run by themselves only for a package that turned it on, with a cost limit; and customers' own agents are covered too. The result is shown before a version is promoted and blocks nothing.

- **Saved tests.** `PUT`, `GET` and `DELETE /v1/agent-context-packages/{name}/tests`: `{"suite", "automatic", "max_cost_millicents"}`. The suite is §7.3's request without a candidate. `POST …/tests/tasks` and `DELETE …/tests/tasks/{task}` change one task, in one transaction. CLI: `gregale agent package tests set|show|failures|add|drop|run|rm`.
- **A hosted agent's test cases.** A suite with `agent` and no `tasks` runs the agent's required test cases (ADR-20261223120000 §5). The suite copies the cases and the agent's released version when it starts, so a release meanwhile changes neither arm.
- **From a failure.** `GET …/tests/failures` lists the newest failed runs of any version with the reason they left (amendment 15). For a hosted agent the answer names it, and `gregale agent capture` makes the case. For a customer's own agent a person writes the prompt and the check; prompts of runs are not stored with a context run, so Gregale cannot fill them in. A task keeps the key of its run (`from_run`). Nothing is drafted or saved without a person.
- **Hosted trials are test runs.** Until now a trial of a hosted agent ran as the agent itself: it delivered its result, could use every tool, and passed when the run ended well, whatever it answered. All hosted trials now run as a release test does, as a version of the hidden agent of dev runs without deliveries, triggers and fan-out, and without tools that act unless the case allows them. A trial of a case passes only when the result meets what the case expects. A run that Gregale ended, or that never started, is an error and not a failure.
- **How a case gets its version.** A run takes a context drive or a checkout, not both, and many cases need a checkout. So a case's run gets its package version as a bound agent does, in every model call: apid writes `agent_context_run_pins` in the transaction that admits the run, and outboundd reads it instead of the agent's binding. It also wins over a context the call names. A call that cannot get the version is refused, because without it the test would say nothing. Such a call is not recorded as a use of the package, so usage, canaries, replays and suggested fixes do not see test runs. A suite with `tasks` keeps its context drives. Files an agent reads itself as `name@live` are the live version's in both arms.
- **Automatic.** apid starts the tests of each ready proposal made since `automatic` was turned on, while its base version is live. A suggested fix is such a proposal. Each proposal is marked in the transaction that starts its suite, so replicas start one. One that cannot be tested records why (`tests_error`). A pull request check (amendment 11) runs the saved tests when the package has no check settings of its own. Turning it off cancels what started by itself.
- **Limits.** `AgentContextAutomaticSuitesPerDay` 20 per account, apart from the 5 suites a person may start and the 20 checks. `max_cost_millicents` (default $2) bounds the model cost of one automatic suite; at the limit it is cancelled with `agent_context_suite_spending_limit` and has no verdict. Calls under way can go over it. A suite a person starts has no such limit.
- **Cost of hosted trials.** It was recorded as 0, because a hosted run's context run is keyed by the run's ID and not by the trial's key. So the limit of a pull request check did not stop hosted trials either. Both now read the run's key.
- **Shown.** `GET …/proposals/{id}` and the proposals of a request for fixes carry `tests`, the newest suite that compared the two versions, `tests_pending` and `tests_error`. The CLI says the result before it promotes.
- **Order of release.** outboundd must be at this version before automatic tests are turned on: an older one ignores the pin, and both arms of a case would run alike.

## Resolved questions

Owner, 2026-12-18:

- **Capture size for context runs:** up to 1 MiB per body, at most 100 calls per integration per day, 3 days (§5). The builder cannot raise or lower it per integration in version 1.
- **Token estimates:** shown for every model. They are marked approximate wherever the provider reports only a total (§5).
- **Runs without an outcome:** excluded from success-rate judging. They still count for tokens and cost, and a canary waits for `min_runs_with_outcome` per arm before judging success (§4, §7).
