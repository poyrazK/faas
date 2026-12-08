# outboundd hand-off on a systemd host (2026-12-08)

The check that ADR-20261128150000 amendment 1 requires before
`faas_outboundd_handoff_enabled` goes on: a reload during a long AI stream,
and the successor loading the caches.

## Setup

- **Host:** the shared EC2 test box (Ubuntu 24.04, systemd 255), idle at the
  time.
- **Binary:** `outboundd` built from `main` at 099b8c9262 with Go 1.26.11.
- **Unit:** a throwaway `faas-outboundd-hotest.service` that mirrors
  `deploy/systemd/faas-outboundd.service`:
  - `Type=notify`, `NotifyAccess=main`;
  - `ExecReload=/bin/kill -USR2 $MAINPID`;
  - `WatchdogSec=60s`, `MemoryMax=512M`;
  - `RuntimeDirectoryPreserve=restart`;
  - `FAAS_OUTBOUNDD_HANDOFF_ENABLED=1`.
- **Database:** a throwaway Postgres 16, migrated, with:
  - a Pro account with one app;
  - an OpenAI AI integration with a sealed placeholder key, a 300 s response
    cache and the semantic cache on;
  - an access token for the app.

  Calls went to the public AI listener with that token.
- **Provider:** an OpenAI-compatible stand-in deployed as a Gregale app.
  - A streamed chat completion sends one chunk a second for 20 s, then
    `[DONE]`.
  - A plain one answers at once.
  - Embeddings are a fixed vector.

  It was deleted and purged afterwards. outboundd only dials public
  addresses, so the stand-in had to be public.

Each run starts a 20 s stream, applies the change at +5 s, makes a probe
call that the previous generation had cached, and waits for the stream.

## Results

| Run | Change at +5 s | Main PID moved | Stream | Probe after the change | Caches | Output tokens settled |
| --- | --- | --- | --- | --- | --- | --- |
| r1 | `systemctl reload` | +0.29 s, old generation kept draining | 200, 20/20 chunks, `[DONE]`, 20.07 s | cache hit (`Age: 65`) | wrote 3 for the successor, successor loaded 3 | +20 |
| r2 | `faas-reload-or-restart` (the converge handler) | +0.40 s (`reload by hand-off … successor pid serves`) | 200, 20/20, `[DONE]`, 20.13 s | cache hit (`Age: 105`) | wrote 3, loaded 3 | +20 |
| r3 | `systemctl restart` | after the old generation drained (+20.5 s) | 200, 20/20, `[DONE]`, 20.12 s | cache hit (`Age: 151`) | wrote 3 "for the next start", new process loaded 3 | +20 |

- **No restarts:** `NRestarts=0` after every run.
- **Old generation exits:** in r1 and r2 it exited once its stream ended
  (`readiness drained`).

## Not covered

- **Semantic hits.** The cached entries were exact response-cache hits.
  Semantic hits use the same snapshot file (`cache_snapshot_test.go`).
- **A failed successor.** A successor that fails its pre-traffic check was not
  forced here. `faas-reload-or-restart` then leaves the old generation
  serving and exits 1. That path is covered by
  `faas-reload-or-restart_test.sh`.
