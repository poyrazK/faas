# ADR-20261203090749: Sealed values move to hybrid post-quantum age keys

- **Status:** proposed (slices 1–3 implemented)
- **Date:** 2026-12-03
- **Amends:** ADR-020 (customer secrets: the sealing key type), ADR-057
  (host.age rotation: a rotation may change the key type), ADR
  20261022111812 §6 (seal domains: a key-type change has no `dual` step)
- **Related:** ADR-20261110210000 (control-plane opening, HSM tiers),
  ADR-178 (fleet identity), ADR-056 and ADR-20261118203000 (off-host
  backups), ADR-1344 §8 (cp-state backup)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

**The outside deadline.** NIST published ML-KEM (FIPS 203), ML-DSA (FIPS
204) and SLH-DSA (FIPS 205) in August 2024, and its deprecation plan (NIST
IR 8547) has RSA and elliptic-curve cryptography deprecated by 2030 and
disallowed by 2035. Executive Order 14412 (2026-06-22) requires federal
high-value systems to use post-quantum key establishment by 2030-12-31 and
post-quantum signatures by 2031-12-31. It binds agencies, not Gregale. On
2026-12-02, after an NSA advisory, Amazon, Anthropic, Apple, Cloudflare,
Google, Microsoft, OpenAI and Oracle jointly backed the US guidance to
"accelerate the migration as soon as possible". Google and Cloudflare target
full post-quantum security by 2029.

The 2026-11-30 Anthropic papers describe a quantum algorithm against the
module lattices under ML-KEM and ML-DSA. The algorithm is faster only
asymptotically. At deployed parameter sets it is slower than known attacks.
Anthropic and the Cryptography Incident Review Group still advise migrating
now. A hybrid construction (ML-KEM plus X25519) is at least as strong as
X25519 alone even if ML-KEM were broken.

**Why this matters for sealed values first.** The threat that is real today
is *harvest now, decrypt later*: an attacker copies ciphertext now and
decrypts it once a cryptographically relevant quantum computer exists.
Signatures are not exposed the same way: a forged signature needs the
quantum computer at the time of the forgery.

**What Gregale has today (review of origin/main 7a2e56ce70, 2026-12-03):**

| Surface | Key establishment | Post-quantum today? |
|---|---|---|
| Internal gRPC/mTLS (`pkg/wire`), writegate, outbound HTTPS from Go daemons | Go `crypto/tls` default, which offers X25519MLKEM768 first since Go 1.24; no `CurvePreferences` is set anywhere in `cmd/` or `pkg/` | **yes** (TLS 1.3 peers that support it) |
| Browser → Cloudflare | Cloudflare's hybrid key agreement | **yes** for most browsers |
| Cloudflare → Caddy origin | depends on the Caddy build's Go version | unverified |
| **Sealed values in PostgreSQL** (every seal domain, `app_secrets`, sealed value history, captures' data keys, trigger configs, OAuth tokens, managed Postgres logins, …) | age **X25519** through `pkg/secretbox` and `pkg/sealdomain` | **no** |
| Host secrets (`host.age`, `/etc/faas/secrets/**`) | age X25519 | **no** |
| cp-state backup bundles (`gregalectl backup seal-cp-state`) | age, recipients parsed with the generic `age.ParseRecipients` | **only if the operator recipients are hybrid** (config only) |
| Off-host PostgreSQL backups | rclone `crypt` remote (symmetric) when `off_host_backup_require_encryption` is on | yes for the transport; the sealed blobs inside are X25519 |
| Signatures (cosign, PKI, internal service assertions, capacity reports, sealed-value writer signatures) | Ed25519 / ECDSA | no; out of scope here |

Two properties make the sealed values the largest exposure:

1. **Sealed values are copied to places that outlive the keys' hosts.**
   They sit in PostgreSQL, in its off-host base backups and WAL (kept 14–16
   days, ADR-20261118203000), in dumps and clones, and, for persistent
   sandbox and crash captures, in object storage.
2. **The recipients are public by design.** CI holds
   `SEAL_DOMAIN_<D>_AGE_RECIPIENT`, nodes stage `<d>.age.pub`, and the
   kid column stores the recipient string. Against a quantum attacker, an
   X25519 recipient plus a ciphertext is enough. The HSM work of
   ADR-20261110210000 keeps *private* identities off disk, which does not
   help here.

**The library is already in the tree.** `filippo.io/age` v1.3.1 (go.mod)
ships `HybridIdentity` / `HybridRecipient` (`age1pq1…`, ML-KEM-768 +
X25519 through HPKE). Measured on the reference Mac (2026-12-03, 2,000
iterations, 38-byte plaintext):

| | X25519 | hybrid |
|---|---|---|
| sealed blob | 238 B | 1,697 B (+1,459 B) |
| recipient string | 62 chars | 1,959 chars |
| identity string | 74 chars | 77 chars |
| seal / open | 252 µs / 252 µs | 198 µs / 267 µs |

The cost is size, not CPU. One age constraint shapes the rollout: **age
refuses to encrypt one file to a hybrid and a classical recipient
together.** `age.Encrypt` fails with "can't mix post-quantum and classic
recipients". Decryption is unaffected: one identity list may hold both kinds
and opens either kind of file.

## Decision

### 1. Every age identity Gregale creates from now on is hybrid

`pkg/secretbox` and `pkg/sealdomain` stop naming `*age.X25519Identity` and
`*age.X25519Recipient` in their APIs. They take thin wrappers over
`age.Identity` / `age.Recipient` that also expose `String()` and `Kind()`
(`classic`, `pq`). Loaders
(`LoadHostKey`, `LoadRecipient`, `sealdomain.LoadReaderIdentities`, the
escrow tooling) accept both encodings: `AGE-SECRET-KEY-1…` /
`AGE-SECRET-KEY-PQ-1…` and `age1…` / `age1pq1…`.

The types are `*agekey.Identity` and `*agekey.Recipient` in a new leaf
package, `pkg/agekey`, so `pkg/secretbox` keeps its dependencies. About 200
non-test files and 425 test files that pass these types through change
mechanically (`gofmt -r`). No sealed format changes: a sealed value is still
an age file, and its header says which kind of stanza it carries
(`-> X25519` or `-> mlkem768x25519`).

In slice 1, every key Gregale generates stays classic
(`agekey.GenerateClassicIdentity`), so the release is behavior-neutral and
can roll back. `pkg/secretbox` also refuses to seal to a hybrid recipient
(`secretbox.ErrHybridSealing`): a hybrid envelope and its `age1pq1…` key id
break the sealed-value and key-id CHECKs until the slice 2 migrations widen
them (§3, §4), so a hybrid key staged too early fails loudly instead of at
the database. `sealdomain.Recipients` refuses one the same way, so a seal
domain writer staged with a hybrid recipient fails its boot rather than
every write. Readers still open hybrid envelopes. The refusal covers values
sealed through `pkg/secretbox`, the ones stored in CHECKed columns. Files
encrypted with age directly (control-plane state backups, Postgres exports,
crash captures, run files) are not refused; slice 1 generates no hybrid key
for them. Slice 2 removes the refusal. Disk-encryption recovery recipients
(`disk_encryption.recovery_recipients`) stay classic: hosts seal each
volume's recovery key with the distribution's `age` CLI, which predates
post-quantum keys, so the manifest refuses `age1pq1…` there with that reason
until hosts ship age 1.3 or later. Slice 3 flips `gregalectl seal-domain init` to hybrid
(`--kind`, default `pq`), and with it the escrow `rotate` workflow
(ADR-20261110210000 §2), which generates keys through it. It ships only once
slice 1 has left the rollback window. `--kind classic` remains for a domain
whose writers still seal to the classical fleet recipient as well. The other
generators stay classical in slice 3 and move with the values they seal:
`gregalectl host-age init|rotate` and vmmd's first-boot `host.age` in slice
6, crash-capture and run-file keys with their domains in slices 4–5. No value
is ever sealed to a mix of kinds.

`scripts/ci/pqcryptocheck` (`make pq-crypto-check`, part of `make lint` and
both CI workflows) fails on any use of `age.X25519Identity`,
`age.X25519Recipient`, `age.GenerateX25519Identity`, `age.ParseX25519Identity`
or `age.ParseX25519Recipient` outside `pkg/agekey`, tests included.
`scripts/ci/sealdomaincheck` counts `agekey.ParseIdentity` as a direct
identity loader exactly as it counted `age.ParseX25519Identity`, so its
baseline is unchanged.

### 2. A key-type change is an ordinary rotation, readers first, with no `dual` step

Because age cannot seal one value to both kinds, the `dual` write mode of ADR
20261022111812 §6 does not exist for this change. The runtime domain already
went from `fleet` to `domain` with no `dual` step, for the same reason. Each
domain D moves like this:

0. **Code.** A release that parses hybrid identities and recipients
   everywhere (§1) ships, and the release before it leaves the rollback window
   (`docs/release-compatibility.md`). Before this, staging a hybrid identity
   would crash a rolled-back reader.
1. **Expand.** The escrow `rotate --domain D` creates a hybrid identity; the
   classical one becomes `<d>.age.previous`. The `seal_domains` role stages
   both to every reader of D. A second probe row, `seal_domain_probe` keyed
   `<d>-pq` (`sealdomain.ProbeKey`), is sealed to the hybrid recipient.
   `seal-domain verify --publish` writes it only on a node that stages the
   classical identity as `.previous` and opens the classical probe with it,
   so a reader staged with an unrelated pair cannot redirect writers.
   Writers still hold the classical recipient and keep verifying against
   the classical row. This step needs D's writers to seal to the domain
   alone (write mode `domain`): in `auto` or `dual` they also seal to the
   classical fleet recipient, and age refuses the mix. A writer whose domain
   and fleet recipients differ in kind fails its boot in every write mode
   (`sealdomain.BootError`), rather than every write. Before that, the
   deploy refuses to stage a post-quantum recipient for writers in `auto` or
   `dual` (`seal-domain verify --recipient-only --writes`), since `init` and
   the escrow `rotate` cannot see the writers' mode. apid checks the
   account domain against each recipient its account writers seal beside:
   the host secret recipient and the fleet identity's.
2. **Switch writers.** Only after every reader of D reports
   `faas_seal_domain_ready{domain="D"}` for the hybrid probe does the role
   render the hybrid recipient into D's writers. From then on, every new
   value in D is hybrid. A rollback is safe because every reader in the window
   holds both identities.
3. **Re-seal.** `gregalectl seal-domain migrate --domain D` walks D's
   registered columns and re-seals every envelope whose header still carries
   an X25519 stanza to the hybrid recipient alone (compare-and-swap, as
   today). This is the existing rotation path: the classical identity is
   `.previous`, which the migration already treats as legacy. Progress:
   `seal-domain migrate --check --previous` counts the values that the
   classical `.previous`, fleet or host identity still opens, fails while
   any remain, and with `--metrics-file` writes
   `faas_seal_domain_classical_envelopes{domain}`. It counts by key, not by
   envelope header, because some columns hold JSON with sealed leaves
   (trigger configs). `agekey.SealedKinds` reads one envelope's header, for
   tests and spot checks. Sealed value history (ADR-20261128195037) is
   re-sealed too, not left to expire.
4. **Contract.** When the count is zero, and no off-host backup older than the
   writer switch remains (14 days of base backups plus 16 of WAL), D's readers
   drop the classical `.previous` identity. Following ADR 20261022111812 §6.4,
   the classical identity is kept offline only, sealed to the (hybrid)
   cp-state operator recipients, until the oldest backup that needs it
   expires, then destroyed.

### 3. The kid stays the full recipient, and its limits grow

A hybrid recipient is 1,959 characters. The first draft turned hybrid kids
into a short fingerprint. The slice 2 audit rejected that. About 20 sites
parse a kid back with `agekey.ParseRecipient`, either to seal to it (managed
Postgres copy, checkpoint and clone records) or to validate it (secret rekey
documents, checkpoint credentials). A fingerprint would need a second kid
format at every one of them. Keeping the full recipient costs about 1.9 KB
per row. That is less than the ciphertext growth (§4), well under the
2,704-byte btree tuple limit for indexed kids (`app_secrets_kid_idx`,
`release_secret_key_retirements` primary key), and needs no change to any
comparison.

What changes are the limits that assume a 62-character classic recipient:

- PostgreSQL CHECKs on 26 `kid`, `key_id` and `recipient` columns:
  `^age1[0-9a-z]{58}$`, `^age1[a-z0-9]+$ AND length(kid) <= 128`, and
  `length(...)` caps of 128, 200, 255 and 256. One migration replaces each with
  `^age1(pq1)?[0-9a-z]+$` and a length of at most
  `api.AgeRecipientMaxBytes` (2,048). The new constraint is added `NOT VALID`
  under a temporary name and validated; the old one is dropped and the new
  one takes its name, because apid's mail readiness queries and later
  migrations look constraints up by name. Every existing row already
  satisfies it. The rename is a contract change, so the slice 2 migrations
  ship in a full release.
- Go validators with the same assumption: `executionpayload` caps a kid at
  255 bytes and `pkg/state` a consumer credential key id at 128. Both move
  to `api.AgeRecipientMaxBytes`.

### 4. Ciphertext caps grow before any writer switches

Hybrid sealing adds 1,459 bytes per recipient. 55 registered sealed columns
have a size cap of 64 KiB or less: 20 at 4,096 bytes, 13 at 8,192, 7 at
16,384, 5 at 65,536, and 10 hosted agent tool bodies at 1,792 to 3,072
(plaintext limit plus 1 KiB for a classic envelope). Seven Go limits in `pkg/api` mirror them, for
example `PostgresCheckpointCredentialCiphertextMaxBytes` and
`InternalMailVerificationCipherMaxBytes`. A value near any of these caps
today would not fit once it is sealed to a hybrid key.

- `api.SealedHybridOverheadBytes` (3,072: two hybrid stanzas add 2,918) is
  added to every such cap: the 53 `CHECK (octet_length(...))` constraints in
  the slice 2 migrations, the seven `pkg/api` constants, the
  outbound-credential and snapshot sealed-key checks in `pkg/state`, which
  move to `api.OutboundCredentialKeySealedMaxBytes` and
  `api.SnapshotSealedKeyMaxBytes`, and the consumer credential and Postgres
  database task login checks there. Plaintext caps, which customers see, do
  not change.
- Rolling the slice 2 migrations back is refused while any row needs the
  wider CHECKs: Postgres checks a `NOT VALID` CHECK on every `UPDATE`, so a
  restored narrow CHECK would fail each later update of a hybrid row.
  Re-seal those rows to a classic key first.
- `secretbox.TestHybridOverheadFitsEveryClassicValue` seals the largest value
  that fit each old cap (4 KiB, 8 KiB, 16 KiB, 64 KiB) to one and two classic
  recipients. It checks that the same value sealed to as many hybrid
  recipients fits the cap plus `SealedHybridOverheadBytes`.
- `sealdomain.TestSealedColumnCapsLeaveHybridRoom` reads `schema.sql`. It
  fails when a registered sealed column has an `octet_length` cap below
  4,096 + `SealedHybridOverheadBytes`, so a new sealed column cannot merge
  with a cap too small for a hybrid envelope, or a cap of 64 KiB or less
  that is still a power of two (nearly every old cap was one), so a missed
  column cannot either. The 10 hosted agent tool bodies are listed there with
  their plaintext limits and need that limit + 1 KiB +
  `SealedHybridOverheadBytes` instead.
  `agentpayload.TestPayloadEnvelopeFitsColumnCaps` seals bodies of those sizes
  to two recipients of each kind.

### 5. Order and target

The order follows exposure: long-lived values that leave the host first.

1. **cp-state backup operator recipients** become `age1pq1…` now. This is
   configuration only (`faas_cp_state_backup_recipients`); the parser already
   accepts them.
2. **`outbound`**: one reader, AI provider keys; the precedent for every later
   domain.
3. **`runtime`**: customer environment secrets, the largest set. If
   ADR-20261110210000 slice 3e (the runtime identity leaves compute) lands
   first, only control-plane readers need the new identity; this ADR does not
   wait for it.
4. **`source`, `storage`, `neon`, `account`, `delivery`, `alerting`, `mail`,
   `mail-verification`, `livequery`, `pipeline`, `build`, `control`**, then
   `host.age` on every node through `gregalectl host-age rotate`.
5. **`edge` and `edge-tls`** last. `edge-tls` protects short-lived
   certificate keys, and TLS 1.3 is forward secret, so a recorded session
   does not become readable when the certificate key does.

`fleet.age` is not migrated. It is retired (`faas_compute_fleet_key_retired`,
ADR-20261110210000 §6) as already planned.

**Target (owner to confirm):** every domain contracted by **2027-06-30**,
well ahead of the 2029 industry targets and the 2030 federal key-establishment
date.

### 6. Relationship to the HSM tiers

Tier A of ADR-20261110210000 §5 wraps an age identity file under an AES-256
key in the HSM. A hybrid identity is a 32-byte seed in a 77-character string,
so Tier A is unchanged.

Tier B replaces per-value age sealing with AES-256-GCM data keys wrapped by
the HSM. That is symmetric and already quantum-safe. When a domain moves to
Tier B envelopes, its hybrid identity retires with that domain's contract.
This ADR covers the time before Tier B and every domain Tier B does not reach.
It does not wait for hardware that has not been bought.

### 7. TLS stays hybrid by default, and a gate keeps it that way

No code changes for TLS. The custom lint check of §1 also fails on:

- a `tls.Config` that sets `CurvePreferences` without `tls.X25519MLKEM768`;
- `MaxVersion` below TLS 1.3 outside a named, allow-listed peer
  (hybrid key agreement needs TLS 1.3);
- a `GODEBUG` of `tlsmlkem=0` in units, Dockerfiles or Ansible.

## Consequences

- New sealed values cannot be decrypted later by an attacker who has recorded
  ciphertext and has a quantum computer. Once a domain contracts, the same
  holds for its old values.
- Values already copied off before the re-seal (old backups, a dump someone
  kept) stay classical. Re-sealing cannot fix a copy that already exists. A
  customer whose secret must survive that threat has to rotate the secret
  itself. The customer docs and the `secrets rotate` guidance will say so.
- Storage grows by about 1.5 KB per sealed value. A one-off
  `pg_column_size` survey before slice 2 records the expected total per
  domain in the evidence.
- Recipients in CI variables and unit files grow from 62 to 1,959 characters.
  GitHub variables (48 KB) and systemd `Environment=` lines are well within
  their limits.
- A rollback across the §2 step 0 boundary is not possible once any hybrid
  identity is staged. The rollout gates make this explicit: no hybrid
  identity is staged while a pre-§1 release is in the rollback window.
- The two-recipient `dual` mode stays available for classical-to-classical
  moves only. `sealdomain.Recipients` refuses `dual` when the kinds differ,
  with an error that names this ADR.

## Alternatives rejected

- **Wait for the HSM's Tier B.** That needs hardware, a key ceremony and a
  re-seal of every column (slices 4–5, not scheduled). Meanwhile every new
  value is harvestable. The hybrid move uses a library already in the tree.
- **ML-KEM alone, without X25519.** The Anthropic result lowers confidence in
  lattices over the long term. Hybrid keeps today's X25519 security as a
  floor, and age offers no ML-KEM-only recipient anyway.
- **Seal to both kinds during migration.** age refuses it by design: the file
  would be only as strong as its classical stanza.
- **Our own envelope (HPKE directly, through `filippo.io/hpke`).** It would
  duplicate what age 1.3 already ships and reviewed, and need a new format
  version in every reader.
- **A short fingerprint as the kid.** It saves about 1.9 KB per row, but
  about 20 sites parse kids back as recipients (§3).

## Rollout

| slice | content | depends on |
|---|---|---|
| 0 | cp-state operator recipients to `age1pq1…` (config) | — |
| 1 | `pkg/agekey` (`*agekey.Identity`/`*agekey.Recipient`, both kinds), every caller moved to it, generation still classic, `dual`/mixed-kind refusal, `pqcryptocheck`, escrow, CD and manifest-credential checks accept `AGE-SECRET-KEY-PQ-1…` (§1, §7) | — |
| 2 | Two contract migrations widening 79 CHECKs under their existing names (26 kid/recipient, 53 sealed-value caps over 55 columns; the two `platform_mail_producer_outbox` caps in their own migration), `api.AgeRecipientMaxBytes` and `api.SealedHybridOverheadBytes` in limits.go and the Go validators, size tests, and secretbox and `sealdomain.Recipients` seal to hybrid recipients (`ErrHybridSealing` removed) (§3, §4) | 1 |
| 3 | Probe per kind (`<d>-pq` row), `migrate --check --previous` and `faas_seal_domain_classical_envelopes{domain}`, re-seal classical to hybrid through the rotation path, `seal-domain init --kind` defaulting to `pq` (so escrow `rotate` too) | 1 out of the rollback window, 2 |
| 4 | `outbound`: rotate, switch writers, re-seal, contract | 1–3, slice 1 out of the rollback window |
| 5 | `runtime`, then the §5 order, one domain per release | 4 |
| 6 | `host.age` on every node | 1 |

## Evidence required

- Slice 1: unit tests open classical and hybrid envelopes with one mixed
  identity list. A rolled-forward reader opens values that a classical-only
  writer sealed.
- Slice 2: the registry size test passes for every sealed column.
- Slice 3: a classical value migrates to a hybrid-only header and the
  census reaches zero (`TestMigrateOutboundClassicalToHybrid`); only a node
  holding the classical identity publishes the hybrid probe, and a later
  hybrid rotation moves only the hybrid row
  (`TestSealDomainHybridProbeNeedsTheClassicalIdentityPostgres`).
- Per domain:
  - `seal-domain verify` passes on every reader for the hybrid probe before
    writers switch;
  - `faas_seal_domain_classical_envelopes{domain}` reaches 0;
  - wake p95 is unchanged on the reference node (open costs about the same,
    so this is a regression check);
  - a restore drill from the newest off-host backup after contract opens with
    hybrid identities only.
- Out of band (owner): confirm the production Caddy build negotiates
  X25519MLKEM768 with Cloudflare; confirm OpenSSH on nodes and CI runners
  offers `mlkem768x25519-sha256`. WireGuard tunnels (agent egress gateway)
  have no post-quantum key agreement without a pre-shared key. That, and
  ML-DSA signatures, are separate ADRs, due before the 2029 industry
  target.
