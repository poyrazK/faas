# agentd_service

Installs and runs **agentd**, the Gregale Agents run driver (ADR-20261027090010,
ADR-20261027090014). agentd claims queued agent runs from Postgres and drives each
through the local schedd's `RunAgent` stream, then delivers the run's result:
webhooks, GitHub comments through githubd, Gregale bucket writes and the
email records apid's mail capture picks up.

The role is included by `bootstrap.yml` only when `faas_agentd_managed=true`.
Agents are dark-launched: apid shows the agent API only to accounts the
internal `agents` capability flag is released to, and schedd serves
`RunAgent` only with `FAAS_SCHEDD_AGENT_RUNS=1` and an agent pool.

## What it writes

| Path | Contents |
| --- | --- |
| `/etc/systemd/system/faas-agentd.service` | the generated unit (`pkg/daemonunitspec/agentd.go`); it leaves agentd idle |
| `/etc/systemd/system/faas-agentd.service.d/50-faas-agentd.conf` | `FAAS_AGENTD_AGENT_RUNS=1` and the feature switches below |
| `/etc/faas/secrets/agentd/agentd.env` | `DATABASE_URL`, from `faas_agentd_env_src` or `faas_agentd_database_url`, 0400 root:root |
| `/etc/faas/tls/agentd/schedd-client.{crt,key}` | agentd's schedd client leaf (`agentd.faas`, pkg/pki feature `agentd`), only for a `tcp://` schedd target; key 0440 root:faas |

agentd also reads `/etc/faas/storage.env` (the artifact store for checkouts
and output files) and dials `/run/faas/githubd.sock` and schedd: its local
socket `/run/faas/schedd.sock`, or `faas_agentd_schedd_target`. A control
plane whose schedd listens only on mTLS TCP (production) sets a `tcp://`
target; the manifest generator writes the same one meterd uses. The role then
issues agentd's own client leaf from the host's CA with `gregalectl pki
issue-feature --feature agentd`, and schedd admits `agentd.faas` by name.
`pki_renew.yml` reissues it within 30 days of expiry.

agentd logs in to Postgres as `faas_shared`, like the other control-plane
daemons that run as the `faas` OS user (ADR-20261023104734 amendment,
`postgres_shared_runtime_role`); it needs no role of its own.

## Variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `faas_agentd_enabled` | `true` | `false` stops agentd and removes its drop-in and secret |
| `faas_agentd_env_src` | `""` | controller-local file with `DATABASE_URL`; this or `faas_agentd_database_url` |
| `faas_agentd_database_url` | `""` | a local-socket `postgres:///…` URL without credentials (peer auth), written to `agentd.env` |
| `faas_agentd_concurrency` | `8` | runs one replica drives at once, 1-256 |
| `faas_agentd_sandbox_concurrency` | `""` | sandbox sessions one replica holds at once, 1-1000; empty keeps agentd's default (64). Size it to the sandbox nodes' memory (ADR-20261205174347 §3) |
| `faas_agentd_checkouts` | `true` | prepare runs' checkouts through githubd |
| `faas_agentd_output_files` | `true` | keep output file contents in the artifact store |
| `faas_agentd_deliveries` | `true` | run the delivery worker |
| `faas_agentd_s3_endpoint` | `""` | the S3 gateway's https origin; empty fails bucket deliveries |
| `faas_agentd_metrics_listen` | `127.0.0.1:9109` | loopback `/metrics`, scraped by the prometheus role |
| `faas_agentd_schedd_target` | `""` | schedd target; empty is the local unix socket, `tcp://` also issues and presents `agentd.faas` |
| `faas_agentd_sandboxes` | `false` | sandbox sessions (ADR-20261027090013); schedd needs `FAAS_SCHEDD_SANDBOXES=1` too |
| `faas_agentd_sandbox_workspaces` | `false` | persisted sandbox workspaces in the artifact store; needs `faas_agentd_sandboxes` |

## Not yet

- A `pkg/db.DaemonMaxConnections` entry, so `postgres_capacity` reserves
  agentd's pool; until then it uses the default budget.
- A readiness probe for release lanes: agentd is an optional control-plane
  unit there, restarted only where it is installed, without a `/readyz`.
- Cross-node schedd (`FAAS_AGENTD_SCHEDD_TARGET` over tcp:// with mTLS).
