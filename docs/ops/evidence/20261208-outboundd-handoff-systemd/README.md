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

## Production unit, full caches (r4, r5)

r1–r3 ran a mirror unit as `ubuntu`. r4 and r5 ran
`deploy/systemd/faas-outboundd.service` itself, with only its paths changed:
`User=faas-outboundd`, `ProtectSystem=strict`, the fleet identity through
`LoadCredential`, and the `98-faas-outboundd-handoff.conf` drop-in rendered from
the role template.

Before the change, 45 calls with ~900 KB answers filled the response cache to
its 32 MiB byte cap (`defaultOutboundCacheBytes`), and their embeddings went
into the semantic cache.

| Run | Change at +5 s | Result | Caches | Memory (`memory.max` 512 MiB) |
| --- | --- | --- | --- | --- |
| r4 | `faas-reload-or-restart` | restarted, because the unit file was newer than the unit's start (the expected path for a changed unit); stream 200, 20/20, `[DONE]` | wrote 73 entries "for the next start", new process loaded them | — |
| r5 | `faas-reload-or-restart` | hand-off, successor pid serves; stream 200, 20/20, `[DONE]` | probe `big:45` a cache hit (`Age: 6`, 921,820 bytes) | `memory.current` max 161 MiB, `memory.peak` 191 MiB, `oom_kill` 0 |

`NRestarts=0` after both.

**Worst case.** r5 held both generations with a full response cache. The
semantic index is capped at 64 MiB (`OutboundAISemanticCacheIndexBytesMax`)
and was not filled: 45 of 2,000 entries. Two generations each holding a full
semantic index add at most 2 × 64 MiB to the measured peak, about 320 MiB,
under the 512 MiB limit.

## Not covered

- **A full semantic index.** See the worst case above.

- **Semantic hits.** The cached entries were exact response-cache hits.
  Semantic hits use the same snapshot file (`cache_snapshot_test.go`).
- **A failed successor.** A successor that fails its pre-traffic check was not
  forced here. `faas-reload-or-restart` then leaves the old generation
  serving and exits 1. That path is covered by
  `faas-reload-or-restart_test.sh`.
