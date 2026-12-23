# ADR-20261025095348 · Parallel-safe compute prepare when the role contract changed

- **Status:** proposed
- **Date:** 2026-10-16
- **Decision:** the phased compute rollout's prepare step runs on every
  existing managed compute host in parallel even when the host's recorded
  bootstrap contract is stale. Prepare never converges OS or roles and never
  records the contract: `bootstrap.yml` ends every host when
  `faas_join_rollout_phase == 'prepare'`, and `node_join.yml` skips the
  contract write in prepare. Prepare stages and verifies the release, runs
  the runtime-base pre-stage, and refreshes the Grype database
  (`supply_chain_scanners/tasks/grype_db.yml`). Activation stays serialized.
  `gregalectl deploy join-node --activate-prepared` probes the node's
  recorded contract (`node_join_contract_probe.yml`, read-only). If it is
  current, activation starts at "Verify the prepared rollout marker" as
  before. If it is stale, activation runs `node_join.yml` from the top:
  roles converge before the drain, the contract is recorded, and the
  pre-stage section is skipped because the prepared marker proves it ran.
  Fresh hosts still take the full serialized join.
- **Why:**
  - The prepare refusal ("requires a current managed-host bootstrap
    contract") made phased mode unusable whenever `node_join.yml`, a shared
    root or any of the 29 compute roles changed. That was 8 of the 13
    release-to-release steps between rc.248 and rc.270, so every production
    rollout ran `full` mode and prepared nodes one at a time.
  - On rc.269, fsn-3's 22-minute node run spent 4.2 min in the pre-stage,
    3.9 min refreshing the Grype database and about 2 min staging and
    verifying the release. None of that touches serving daemons, but `full`
    mode serialized it per node. Moving it into the parallel prepare saves
    about 8–10 min per node, so the saving grows with the fleet.
  - The refusal existed to keep role convergence, which can restart daemons,
    from running on several serving nodes at once. This decision keeps that
    guarantee: roles still converge one node at a time, inside activation.
- **Consequences:**
  - A stale-contract activation re-runs the release staging tasks of the
    first play. They are idempotent (checksummed copies, a verified
    re-download), so they cost little next to role convergence.
  - The pre-stage runs the candidate before that release's role changes are
    applied. If the candidate needs a resource only a changed role creates,
    the pre-stage fails during prepare. No node has been drained at that
    point; the operator re-dispatches with `compute_rollout_mode=full`.
  - If a role change alters a base reference, the bases staged during
    prepare are the old ones. The serving imaged stages the new ones before
    READY after the switch: correct, just slower for that release.
  - Two prepare jobs now run at once on the control plane's runners
    (`gregale-cp`, `gregale-cp-2`), adding a few minutes of SSH and transfer
    load to the 2-vCPU control plane during a rollout.
  - The rollout report records `roles_converged` when an activation
    converged roles.
- **Rejected alternatives:**
  - Converging roles during prepare: roles can restart daemons, which on
    every node at once is a fleet-wide outage.
  - Always activating from the top: it re-runs the first play even when the
    contract is current, slowing the common fast path. The probe keeps it.
  - Per-role incremental convergence: a larger saving, but every input a
    role reads from outside its directory would need to be in its hash.
    Left as a possible follow-up.
- **Builds on:** the bootstrap contract hash (`joinBootstrapContractHash`)
  and the prepare/activate split of `gregalectl deploy join-node`
  (`--prepare-only`, `--activate-prepared`).

## Amendment 1 (2026-12-22): existing nodes prepare one at a time

`cd-platform` now prepares nodes one after the other on the per-node path
(`max-parallel: 1`). That is the path production-us uses, because its nodes
keep their own PKI (`compute_pki_source=live-node`).

- **Why:**
  - The runtime-base pre-stage is not safe on two nodes at once. When a release
    changes a base, both nodes build it, the later publication supersedes the
    earlier one, and the earlier node's scan is refused with "runtime inputs
    changed after admission". It failed rc.314 on 2026-11-01 and, after
    #6263 taught a stage to adopt the winner, rc.373 on 2026-11-22.
  - Since rc.373 the operator scripts avoided it by dispatching one run per
    node. Each release then ran the control-plane stage twice, and the first
    node's run always ended red, because the fleet convergence gate needs
    every node. A real convergence failure looked the same as the expected one.
- **Consequences:**
  - One dispatch carries every active node again, as the runbooks say, and its
    convergence gate means what it reports.
  - The second node reuses the bases the first one published instead of
    building and uploading them again.
  - Prepare takes as long as both nodes together. On three two-node rollouts on
    2026-11-22 each node's prepare took 3 to 8 minutes. The one-run-per-node
    workaround already paid this, plus a second control-plane stage.
  - Prepare still drains nothing. Activation is unchanged.
- **Not changed:** the shared-PKI batch path (`join-fleet --prepare-only`)
  keeps two nodes at once. No current fleet uses it; it has the same race.
- **Rejected:** retrying a refused pre-stage. Both nodes would still build and
  upload the same multi-GB base, and each retry can supersede the other again.
