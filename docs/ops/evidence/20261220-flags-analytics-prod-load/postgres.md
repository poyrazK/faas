# Postgres during the flags load runs (2026-12-20)

Snapshots of the control-plane database (`faas`) taken with the runbook's
query before, during and after each run; raw output in `pg/`.

| Snapshot | Time (UTC) | Connections (of 190) | Active | Deadlocks | `analytics_events` |
|---|---|---|---|---|---|
| Scale, first run, before | 14:04:52 | 149 | 1 | 23 | 18 MB |
| Scale, first run, reads | 14:10:16 | 149 | 2 | 23 | 24 MB |
| Scale, first run, ingest | 14:13:12 | 149 | 1 | 23 | 42 MB |
| Scale, first run, after | 14:22:32 | 151 | 2 | 23 | — |
| Scale, passing run, before | 14:32:01 | 148 | 1 | 23 | 19 MB |
| Scale, passing run, after | 14:38:26 | 145 | 1 | 23 | 49 MB |
| Hobby, before | 14:40:10 | 142 | 1 | 23 | 22 MB |
| Hobby, reads | 14:44:13 | 143 | 1 | 23 | 23 MB |
| Hobby, after | 14:46:50 | 143 | 1 | 23 | 37 MB |

Connections stayed flat and well below the limit, at most two were active
at once, deadlocks did not move, and there were no recovery conflicts. The
table grew with the events sent and its dead tuples come from the journeys
deleting their projects afterwards. The passing Scale run's "during"
snapshot (`pg/pg-during-scale.txt`) was taken after the run had ended; the
first Scale run, which drove the same reads and ingest, has the
under-load snapshots.
