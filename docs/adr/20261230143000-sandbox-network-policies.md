# ADR-20261230143000 · Named network policies for sandbox sessions

- **Status:** proposed (owner decisions, 2026-12-30: an edit updates the running sandboxes; a session on a policy can only narrow it; a policy holds allow and deny rules and report-only, not exit settings; all plans, 1/5/20/100 policies). Off until the operator turns on `FAAS_SANDBOX_NETWORK_POLICIES`.
- **Date:** 2026-12-30
- **Amends:** ADR-20261117091026 §2 (what a session's effective policy is made of) and ADR-20261210094342 §1 (`network` in an update).
- **Builds on:** ADR-20261211105334 (port and address rules), ADR-20261228185458 §6 (report-only rules).

## Context

A web session's egress rules come from two places: the account's default policy, which holds for every session, and the rules given at create, which hold for one. A customer who runs three kinds of agent needs three sets of rules, repeats each in every create call, and to close a host during an incident must change every running session one by one.

## Decision

### 1. The policy

- A policy has a name (unique in the account), `allow` and `deny` rules in the forms sessions take, and `enforcement` (`enforce`, or `report` to only mark in the traffic log).
- `GET /v1/sandbox-network-policies`, and `GET`, `PUT` and `DELETE /v1/sandbox-network-policies/{name}`. `PUT` creates the policy or replaces its rules whole. Reads take `sandboxes:read`, changes `sandboxes:write`.
- Its allow rules must fall under the account's, as a session's must.
- `revision` rises when the rules change. Saving the same rules again changes nothing.
- A policy that a session not yet ended uses cannot be deleted (409), nor one that a kept checkpoint's source used: a start from the checkpoint would lose its limit.
- `none` is reserved: `network.policy: "none"` in an update takes a session off its policy.

### 2. A session's effective rules

`network.policy` names the policy, at create and in `PATCH /v1/sandboxes/{id}/network`. It needs `network.mode` `web`.

- **Allow** is what the account's policy, the named policy and the session's own rules *all* open. **Deny** is all their deny rules together.
- Own allow rules outside the policy are refused at create and in an update.
- A side that only reports goes to the reported rules instead, and bounds nothing.
- **Nothing in common is not "everything".** An empty allow list opens every name. When an edit leaves a session with no common rule, `nothing-allowed.gregale.dev` goes on both its allow and its deny list, and deny wins. A reserved name such as `.invalid` would not do: nodes refuse it in a rule and end the session.
- Brokered credential hosts join a session's own allow list as before, but only inside the policy.
- In an update, a missing `network.policy` keeps the policy, so changing a session's own rules never drops the limit by accident. Naming another policy replaces the session's own rules too, since they may not fit it.
- Any `sandboxes:write` key may move a session to another policy or off it. The account's default policy stays the limit such a key cannot pass.

### 3. Edits reach running sessions

- A session's row keeps the policy's id, the policy revision its rules were computed from, and its own rules.
- apid runs a sweep every 2 seconds. It finds sessions behind their policy's revision, computes their rules again, and writes them through the live update path (ADR-20261210094342 §3–§4), which cuts connections the new rules refuse and closes a session that cannot apply them.
- Each write checks the network revision it was built from, so a change by the customer wins and the sweep reads again. Every apid may run the sweep.
- A session whose rules come out the same only has its policy revision moved. Its VM is not asked to do anything.
- A booting session is left for a later pass and takes the edit once it is ready. A paused or queued one takes it at its next start.
- A policy answers `sandboxes: {active, pending}`, so a customer sees when an edit is everywhere.
- A change of the *account's* policy still reaches new sessions only. A later edit of a named policy also brings in the account's rules of that moment.
- Forks and checkpoint starts keep the policy, and start with its current rules: the source may have ended, or run on a node that takes no live update, before an edit.
- A forward credential's service is reached by the egress gateway, not by the session, so closing that service in a policy would not stop the forward. The sweep then denies the hosts the credential forwards *from*, which stops those requests and cuts their connections. Opening the service again undoes it. These deny rules come on top of the 200 counted in §4; a session pushed past 200 by them ends rather than keep forwarding.

### 4. Limits and rollout

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `SandboxNetworkPoliciesMax` | 1 / 5 / 20 / 100 |
| `SandboxNetworkPolicyDenyRulesMax` | 60 |
| `SandboxNetworkPolicyOwnDenyRulesMax` | 39 |

A node takes at most 200 deny rules for one session and ends a session that has more. The account's 100, the policy's 60, the session's 39 and one for `nothing-allowed.gregale.dev` add up to that, so no edit can end a session this way. Allow rules past a node's 100 are left out, which only closes more.

- The migration only adds. vmmd, schedd and agentd need no change.
- The switch goes on after every apid runs the release: an older apid's update would drop a session's policy. It needs `FAAS_SANDBOX_EGRESS_POLICY` and `FAAS_SANDBOX_NETWORK_UPDATE`.
- Turning it off refuses new use and stops the sweep. Sessions keep the policy and the rules they have, and can still change their own rules and credentials within it.

## Consequences

- One edit can cut connections in many sessions at once. That is the point in an incident, and a mistake reaches as far.
- A rule without a port and one that names port 443 have nothing in common, as in ADR-20261211105334 §2. Changing `example.com` to `example.com:443` in a policy closes the host for sessions whose own rule is `example.com`.

## Rejected alternatives

- **New sessions only.** Closing a host would still mean finding and changing each running session.
- **Letting own rules go past the policy.** The policy would be a starting point, not a limit.
- **Static address and egress proxy in the policy.** They are fixed when a VM starts, so an edit could not reach running sessions.
- **Resolving the policy in vmmd.** Every node would have to follow policy changes; computing in apid keeps vmmd's input as it is.
