# Runbook: move private identities out of GitHub into the control-plane key escrow

ADR-20261110210000 §2. Until this runbook is done, the GitHub environment
secrets `FLEET_AGE_KEY` and `SEAL_DOMAIN_<DOMAIN>_AGE_KEY` hold every private
identity that opens customer secrets, and any production CD job receives
them. Afterwards GitHub holds only the public recipients
(`FLEET_AGE_RECIPIENT`, `SEAL_DOMAIN_<DOMAIN>_AGE_RECIPIENT`), and CD reads the
identities from `/etc/faas/secrets/key-escrow/` on the control-plane host
(`CP_HOST`) over SSH pinned to `COMPUTE_KNOWN_HOSTS`.

The escrow is a `0700 root:root` directory of `0400` files named
`<name>.age` (`fleet`, `outbound`, `source`, `alerting`, `storage`,
`control`, `delivery`, `account`, `runtime`, `build`, `edge`, `edge_tls`).
No daemon loads it. It is the key store `secretd` will use (slice 3) and the
one the HSM wraps (slice 4).

Do each environment separately: `production`, then `production-us`.

## 1. Escrow the current identities

1. Run **Actions → Seal-domain key escrow** from `main`, environment
   `<env>`, mode `status`. Every name shows `missing`.
2. Run it again with mode `put`. Each name whose secret is set prints
   `escrowed` (or `unchanged` on a re-run); unset ones print `skipped`. A
   name that prints an error already holds a *different* identity in the
   escrow: stop and find out why before continuing, because `put` never
   replaces one.
3. Run mode `status` again and check that every domain the environment uses
   shows `present`.

Nothing is printed except names and states.

## 2. Switch CD to the escrow

1. In the GitHub environment `<env>`, add the **variable** (not secret)
   `SEAL_DOMAIN_KEY_SOURCE` = `escrow`.
2. **Delete** the secrets `FLEET_AGE_KEY` and every
   `SEAL_DOMAIN_<DOMAIN>_AGE_KEY`. Keep the `_RECIPIENT` secrets.
   CD refuses to run in escrow mode while any of them is still set.
3. Run a normal platform rollout of a release that contains
   `scripts/ci/key_escrow.sh`. An older release fails with "predates the key
   escrow"; that is expected, since it can only read the deleted secrets.
   - The control-plane converge and the compute joins fetch only the
     identities their role needs, use them for that step, and delete them.
   - Each join still proves the staged identities open their domain probes
     (`fleet-seal verify`) before the node is activated, so a wrong escrow
     file fails the join instead of a wake.

Rollback: set `SEAL_DOMAIN_KEY_SOURCE` back to `secrets` **and** restore the
deleted secrets from the escrow. That needs root on the control plane, so
prefer fixing forward.

## 3. Rotate everything GitHub held

Before 2026-11-10 any branch could request the production environments
(ADR-20261110210000 §1), and every production job received these
identities. Treat them as exposed and rotate each domain, one at a time,
only after step 2. Never rotate through GitHub secrets: that would put the
new identity where the old one leaked.

Per domain:

1. **Rotate.** Actions → Seal-domain key escrow, mode `rotate`, domain `<d>`.
   On the control plane, `gregalectl seal-domain init` generates the new
   identity straight into the escrow; the old one is kept as
   `<d>.age.previous`. The run prints only the new public recipient.
   It refuses while an earlier rotation of the domain is still unretired.
2. **Publish the recipient.** Set the secret
   `SEAL_DOMAIN_<D>_AGE_RECIPIENT` to the printed value.
3. **Roll out.** The next platform rollout stages both identities on every
   reader (the role's `faas_seal_domain_<d>_previous_identity_src`), so
   values sealed to either open, and writers seal to the new recipient.
4. **Re-seal** every value of the domain to the new identity:
   `sudo gregalectl seal-domain migrate --domain <d> ...` on a host of the
   domain's reader, as in `docs/runbooks/seal-domains-rollout.md` (it lists
   the host and the `--db-env` per domain), then
   `gregalectl seal-domain verify`.
5. **Retire.** Mode `retire`, domain `<d>`, then roll out again: readers drop
   the old identity.

`gregalectl seal-domain init`, and so `rotate`, generates a hybrid
post-quantum identity (`AGE-SECRET-KEY-PQ-1…`, recipient `age1pq1…`;
ADR-20261203090749). A classical-to-hybrid rotation follows the same steps,
with three differences:

- Rotate a domain only once its writers seal to the domain alone (write mode
  `domain`). In `auto` or `dual` mode they also seal to the classical fleet
  recipient, and age refuses to seal one value to both kinds, so every write
  in the domain would fail.
- Readers publish a second probe for the hybrid key (`seal_domain_probe` row
  `<d>-pq`). `seal-domain verify --publish` writes it only on a node that
  stages the classical identity as `<d>.age.previous` and opens the classical
  probe with it. Writers still on the classical recipient keep verifying
  against the classical row.
- Before **Retire**, `sudo gregalectl seal-domain migrate --domain <d> --check
  --previous --metrics-file <textfile>` must pass: it fails while the
  classical previous, fleet or host identity still opens a value, and writes
  `faas_seal_domain_classical_envelopes{domain="<d>"}`, which must be 0. It
  refuses to run on a node without `<d>.age.previous`.
- The deploy refuses a post-quantum `<d>.age.pub` while
  `faas_seal_domain_<d>_writes` is empty (auto) or `dual`
  (`seal-domain verify --recipient-only --writes`).
- If a move to a post-quantum key is abandoned after readers published
  `<d>-pq`, and no writer was ever switched to that recipient, a later attempt
  with a new post-quantum key fails verify: only the abandoned key could move
  that probe. Remove that row with the break-glass recipe
  [Clear an abandoned post-quantum seal-domain probe](../break-glass/database-repair.md#clear-an-abandoned-post-quantum-seal-domain-probe),
  then publish again. Never do this while a writer seals to the recipient in
  that row: values sealed to it would be stranded.

## 4. Add a new domain

A domain added after the switch (`neon`, `consumer`) gets its first identity
the same way, never through a GitHub secret: Actions → Seal-domain key
escrow, mode `init`, domain `<d>`. `gregalectl seal-domain init` generates
it straight into the escrow, and the run prints only the public recipient;
it refuses when the escrow holds one already. Set
`SEAL_DOMAIN_<D>_AGE_RECIPIENT` to that value and roll out: CD fetches the
identity for the domain's readers from then on. Run `init` before setting
the recipient, or the rollout fails fetching an identity the escrow lacks.

The fleet identity is not rotated. It is retired
(`faas_compute_fleet_key_retired`, then the control-plane contract).

`gregalectl` names the edge-tls domain `edge-tls` (and `preview-tls`); the escrow, CD and the
workflow name it `edge_tls` (and `preview_tls`). `key_escrow.sh` maps between them.

## Checks

- `Actions → Seal-domain key escrow`, mode `status`: what the escrow holds.
- The environment has no secret whose name ends in `_AGE_KEY`.
- A CD run's log shows `key_escrow` fetches and no "predates" error.
