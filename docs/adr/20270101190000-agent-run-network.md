# ADR-20270101190000: An agent run may reach the network its agent asks for

- **Status:** proposed (owner decisions N1–N4, 2027-01-01). Nothing is built.
- **Date:** 2027-01-01
- **Amends (when accepted):** [ADR-20261027090010](20261027090010-agent-runs-and-agent-step.md)
  (a run has no network but the relay: this becomes the default, not a rule) and
  [ADR-20261214155209](20261214155209-sandbox-usage-and-live-stats.md) amendment 5,
  point 4 (runs have no egress to meter).
- **Builds on:** [ADR-20261112121456](20261112121456-sandbox-web-egress-on-the-tenant-gateway.md)
  (`web` egress), [ADR-20261117091026](20261117091026-sandbox-egress-domain-policy.md)
  (domain policy), [ADR-20261224160000](20261224160000-code-runs-reach-named-hosts.md)
  (a code run with an allowlist), [ADR-20261231150500](20261231150500-agent-environments.md)
  (`setup`).

## Context

A hosted agent run has no network device. Model and tool calls go through the
relay, and nothing else leaves. `setup` gives a run its packages, but an agent
still cannot run a test that calls a service, read a documentation page with its
own tools, or add a package it finds it needs. Customers whose input is their own
should be able to make that choice.

The risk is real. An agent reads text that others wrote, and such text can tell
it to send the source code away. Without a network it cannot. So the choice has
to be explicit, narrow by default and visible.

## Owner decisions

- **N1.** Four modes: `none` (default), `registries`, `allowlist`, `web`.
- **N2.** Hobby, Pro and Scale.
- **N3.** A pull request from a fork gets no network unless the agent's settings
  allow it.
- **N4.** `setup` first, then this.

## Decision

### 1. What a developer writes

```yaml
agents:
  - name: fix-ci
    harness: { preset: claude-code }
    network: registries            # the short form
```

```yaml
    network:
      mode: allowlist
      allow: [api.stripe.com, docs.example.com]
      forks: false                 # the default
```

| Mode | Reaches |
|---|---|
| `none` | nothing but the relay, as today |
| `registries` | the public package registries a sandbox session reaches in this mode, on 443 |
| `allowlist` | the named domains and every name below them, on 80 and 443 |
| `web` | public names on 80 and 443 |

- `allow` takes 1 to 20 names, with the rules of `ExecutionNetworkAllowMax`: no
  addresses, ranges, ports or wildcards. It belongs to `allowlist` only.
- The field is part of the version. It is left out when it is `none`, so an
  agent that does not use it gets no new version.
- It works with any harness, `build` and `setup`.
- It opens no way in: a run has no preview URL and accepts no connection.

### 2. The path

A networked run boots with the network of a sandbox session in the same mode.
`allowlist` is `web` with the names as its allow policy, as for a code run. So it
inherits what is built and tested there: the gated resolver, the closed private
and metadata ranges, the connection rates, the domain budget of the plan
(`SandboxWebDistinctDomains`), the blocklist, the flow log, the abuse hold, the
MAC guard and the node's egress route.

- **The account's egress policy applies.** It is the customer's limit on what
  its machines reach, so a run must not be a way around it. A run reaches what
  both the account's policy and its own list open.
- **The relay stays as it is.** Model and tool calls still go through it. No
  credential enters the VM because of this ADR.
- **The guest must know.** The request names the mode. An older guest refuses it.

### 3. Forks

- Before a run with a pull request starts, agentd asks githubd whether the head
  is in the same repository. Only a clear yes gives the run its network. A fork
  without `forks: true`, and a head repository that was deleted, get `none`.
- When githubd cannot answer, the run waits and tries again, as for its checkout.
- Such a run is not failed: most of a review needs no network. Its timeline says
  `network: none (pull request from a fork)`, and a preset is told in its notes,
  so it does not spend its time on failing downloads.
- The answer is stored on the run. A restarted, continued or rewound run, and the
  members of a fan-out, never get more than the run they come from.
- `network.forks` is not `forks` of the trigger. The trigger's setting lets a fork
  start a run. This one also lets that run send data out.

### 4. Tools and outside content

A capability policy can refuse tools after a run has read outside content. That
rule looks at calls through the relay, and a network of its own is a way past it.
Two rules follow:

- A run in mode `allowlist` or `web` counts as one that has read outside content
  from its start, because its first download may be that. `registries` does not
  change this.
- The docs say in the section on tool policies that `web` lets an agent send what
  it read to anyone, whatever the policy refuses.

### 5. Start, pause and cost

- **Cold boot.** Preset snapshots have no network device. A networked run cold
  boots, like one with a setup. Networked snapshots can follow, as they did for
  code runs (ADR-20261224160000 amendment 1).
- **No pause while it waits on the model.** The pause needs a VM with no other
  flow. A networked run keeps running, and that time is billed. The docs say so.
  A later slice can use the conntrack check of sandbox sessions.
- **Bytes count** toward the plan's monthly egress, as a sandbox session's do. The
  recorder that exists for sessions also records runs.

### 6. Fails closed

- schedd sends the mode and the names, and vmmd answers with what it applied.
  Without that answer schedd destroys the VM before the run's request reaches it,
  and the run fails as Gregale's fault.
- A node that cannot carry web egress refuses the boot, and placement tries
  another one.
- When a networked run ends, vmmd logs the domains it was granted and refused,
  because a run can be shorter than two polls of the flow log. The run view shows
  the same list, at most 50 names.

## Slices

Each is off behind the platform flag `agent_run_network`.

1. **vmmd, schedd, guest:** the network of a run VM, the answer of §6, the log
   line, and the metal test: each mode reaches what it should and nothing else.
2. **The setting:** manifest, API, version, plan check, account policy, forks,
   taint, timeline, docs, CLI.
3. **Egress metering** and the list of reached domains in the run view. Before the
   flag is opened to anyone but the owner.
4. **Later, if used:** networked preset snapshots, and the pause.

Release order: guest and vmmd, schedd, githubd, agentd, then apid.

## Rejected

- **`web` as the default.** Every agent that reads an issue could send out the
  repository it works on.
- **A per-run override in the API.** A caller that can start a run could then
  widen what the repository's owner declared. Narrowing per run can be added.
- **Failing a fork's run.** The review is still worth having.
- **An HTTP proxy over the relay.** Tools would need proxy support, and the traffic
  would leave from the control plane's address (ADR-20261224160000).

## Open

1. Address ranges and other ports, such as a test database: sandboxes have both
   (ADR-20261211105334), so they can be added when a customer asks.
2. A static egress address for runs.
