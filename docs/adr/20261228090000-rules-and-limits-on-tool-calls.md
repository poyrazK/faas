# ADR-20261228090000 · Rules on a tool call's arguments, and limits per run

- **Status:** proposed (owner decisions 2026-12-28: a rule can allow, ask or refuse; limits per call and per run; a rule that cannot be checked asks for approval)
- **Date:** 2026-12-28
- **Extends:** ADR-20261027090016 (capability gateway), ADR-20261227160000 §2 (caller tools)

## Context

A capability policy sets one mode per tool: allow, approve or deny. A support agent
that may refund up to $50 alone therefore has two bad choices. Either every refund
waits for a person, or none does. AWS Bedrock AgentCore answers this with Cedar
policies on a tool's input.

## Decision

### 1. Rules

1. `capability_policy.rules` is a list of `{tool, when, mode, reason}`. A rule matches
   when every condition of `when` holds. Its `mode` then replaces the tool's own for
   that call, whether it is stricter or looser.
2. When several rules match, the strictest decides: `deny`, then `approve`, then
   `allow`. The order in the list means nothing. When none matches, the tool keeps its
   own mode.
3. A condition is `{argument, op, value}`. The comparisons are `equals`, `not_equals`,
   `in`, `not_in`, `less_than`, `at_most`, `more_than`, `at_least`, `starts_with`,
   `ends_with`, `contains` and `present`. There is no expression language and no
   regular expression: a policy must be readable by the person who approves it.
4. A list argument needs every entry to match for an `allow` rule, and one entry for
   the others. A loosening rule can then never be met by one good entry among bad ones.
5. A rule names a tool that the policy allows or approves. A denied tool is not
   offered to the model, so a rule cannot open it.

### 2. A rule that cannot be checked asks

An argument that is missing, has another type, appears twice, differs only in the case
of its name, or is a number too large to compare makes the rule uncertain. If no other
condition already rules it out, the call waits for approval. The tool on the other side
may read such a call differently than Gregale does, so neither "matches" nor "does not
match" is safe.

### 3. Limits

1. `capability_policy.limits` has at most one entry per tool: `calls`, a `sum` over one
   number argument, or both. `over` says what happens past it, `deny` (default) or
   `approve`.
2. outboundd counts a call before it runs, in one transaction with the run's tool-call
   budget, so calls that arrive together cannot pass the limit. A call that then fails
   still counts: its effect is unknown.
3. A person's approval lets a call pass a limit whose `over` is `approve`. It does not
   let a call pass one that denies. When another call uses up the limit first, the call
   is decided again, so it waits for approval where the limit asks.
4. The counts belong to the run and survive a restart. A rewound, continued or fan-out
   run and each turn of a conversation are new runs that start at zero.
5. Totals over several runs or per day are not built.

### 4. The older rules stay above

A run that read outside content still needs approval for a tool that acts, and
`taint_mode: deny` still refuses it, whatever an `allow` rule says. Closing a session
is never stopped by a rule or a limit, because that would leave the session open.

A call that waits for one of these reasons and also passes a limit says both in
`detail`, because the approval covers both.

### 5. Nobody answers in a test

Test cases, prompt-fix replays and other unattended runs carry `unattended`, which only
Gregale sets. A call of theirs that would wait is refused. For a tool that a test case
allows by name, rules and limits that ask do not apply; those that refuse do.

### 6. Trying rules on past runs

`gregale agent rule check` evaluates the rules of the local `gregale.yaml`, on one call
or on the calls past runs recorded, with the same code as the gateway. It needs
`record_content` for the arguments and changes nothing. A run that started with an
outsider's text is checked as one (`input_untrusted` on the run). A call without recorded
arguments still counts towards `calls`; the tool's `sum` is then reported as unknown.

Values keep what the file says: numbers keep every digit, and a date is text.

### 7. Where it is enforced

outboundd decides every call. apid evaluates the rules again for the tools it runs
itself (browser, sandbox, desktop), so holding a run's lease is not enough to skip one.
Limits are checked only in outboundd, which is the one place that counts.

The approval has a new `reason`, `rule` or `limit`, and `detail` with the rule's text.
A customer of a sold agent does not see `detail`: it is the seller's policy.

## Limits

| Constant | Value |
|---|---|
| `AgentPolicyToolRulesMax` | 64 rules and limits per version |
| `AgentToolRuleConditionsMax` | 8 conditions per rule |
| `AgentToolRuleValuesMax` | 100 values in a list |
| `AgentToolRuleTextMaxBytes` | 256 bytes for a text value or a reason |
| `AgentToolRuleDetailMaxBytes` | 1,024 bytes of `detail`; longer text is cut |
| `AgentToolSumMax` | 10¹², at most 9 decimals |

## Rollout

`faas_agent_tool_rules` (`FAAS_AGENT_TOOL_RULES` on apid) is off, and apid then refuses a
version with rules or limits. Turn it on only when apid, outboundd and agentd all run a
release that has it: an older outboundd ignores rules it does not know. For the same
reason, do not roll outboundd back below that release while a version has rules.
Turning the switch off does not stop enforcement for versions that have rules.

## Rejected

- **Cedar or CEL.** More power than the cases need, and a second language to review.
- **Refusing a call that cannot be checked.** A tool that adds an argument would break
  the agent, where a person can see the call and decide.
- **Limits per day or per tenant.** They need a counter shared by runs that no run owns.
  The per-run limit and the AI budget cover the first cases.
