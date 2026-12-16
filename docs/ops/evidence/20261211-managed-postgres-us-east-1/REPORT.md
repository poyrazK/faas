# Neon us-east-1 backend — 2026-12-11

## Result

The new production backend `neon-production-use1` (Neon `aws-us-east-1`,
fingerprint `c11509d2d89b8185fcb3275e9052f3cec6e76d8ce283ede41f7cc7906b1ebfc4`)
passed the live provider contract (45/45 checks) and the database and binding
lifecycle smoke (11/11). The checks ran against disposable projects in the
Gregale Neon organization, and both runs removed their projects. Afterwards the
organization held 19 projects, all in us-east-2, as before.
[ADR-20261028103115 amendment 1](../../../adr/20261028103115-managed-postgres-production-provisioning.md)
makes this backend the production default.

Production provisioning does not use a qualification artifact
(ADR-20261028103115). This evidence supports the operator's production
approval of the fingerprint above. The run skipped the durable catalog stage,
so it emitted no staging approval, and its staging readiness stays
`approval_missing`. That is expected.

| Area | Result |
| --- | --- |
| Configuration preflight (`--check-config`) | all checks passed; fingerprint as above |
| Provider contract, version 8 | 45/45 passed (second run) |
| Database and binding lifecycle | 11/11 passed |
| Scale to zero | suspended and woke through a real connection; first wake 1,207 ms (not an SLO) |
| Credentials | runtime restricted, migration separated, read-only, Data API and Auth logins isolated, rotation preserves data, revocation ends sessions |
| Class resize, idle-policy update, deletion hold | passed |
| Storage resize, major upgrade | `false` in the report (not exercised) |
| Leaked provider resources | none |

The [sanitized summary](acceptance-summary.json) keeps the check names,
boolean evidence, timings and the SHA-256 of the private report. The private
report stays on the control plane.

## Why us-east-1

IPv4 TCP connects from the compute nodes on 2026-12-11:

| From | us-east-1 | us-east-2 |
| --- | --- | --- |
| bhs-2 | 15.6 ms | 22.8 ms |
| bhs-3 | 16.2 ms | 22.8 ms |

Guests have no IPv6 egress (bhs-2 has no IPv6 masquerade rule), so they
already connect over IPv4. A Data API request makes about 4.5 database round
trips, so it spends about 30% less time on the database.

## First run and the probe fix

The first run (10:56–11:04 UTC) passed 22 of 23 provider checks. It stopped at
`auth_credentials_probe` with `unavailable` even though each Auth credential
check in it had passed. The probe's cleanup dropped its `auth.` fixture table as
the customer schema owner, which is denied the auth schema, so the cleanup
always failed against a live provider. The probe arrived with ADR-1190 after
the October qualification and had not run live before. It is not related to the
region. The fix: the Auth login drops its own fixture, and the cleanup drops
only the public one. With the fix, the second run (11:11–12:06 UTC) passed every
check. Neither run left a project behind.

## Inputs

- The qualifier was built from branch `feat/pg-us-east-1` with the probe fix
  and run on bhs-1 with `FAAS_ENVIRONMENT=staging`. Its configuration held only
  the new backend. The Neon key came from the host's provider environment file
  and never left the host.
- `FAAS_MANAGED_POSTGRES_QUALIFY_LIVE=true`,
  `FAAS_MANAGED_POSTGRES_QUALIFY_LIFECYCLE=true`, region `us-east-1`, resource
  IDs `qualify-use1-20261211` and `qualify-use1-20261211-b`, and
  `FAAS_MANAGED_POSTGRES_QUALIFY_CONTINUE_AFTER_USAGE_FAILURE=true`, because a
  new project has no settled usage hour. Usage still passed.
