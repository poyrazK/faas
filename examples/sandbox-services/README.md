# Postgres and Valkey sandbox

This template starts Postgres and Valkey alongside a Node 22 environment.
Gregale waits for both services before marking the session ready.

From the repository root, publish the template and start a session.

```sh
gregale sandbox template publish ./examples/sandbox-services
gregale sandbox session create --template sandbox-services
```

Connect from inside the sandbox with these development URLs.

- Postgres uses `postgresql://app@127.0.0.1:5432/postgres` with no password.
- Valkey uses `redis://127.0.0.1:6379`.

Both servers listen on loopback. Postgres data and its write-ahead log use
the workspace volume in persistent sessions and disk-backed scratch under
`/home/app` in ephemeral sessions. Postgres reopens the same database after a
service restart or a cold resume with its persistent volume. Run
`sandbox-services start` inside the session to restart the pair after a service exits.

Server-side workspace snapshots skip the `.sandbox-services` directory. Use
`pg_dump` to save a portable Postgres backup elsewhere under `/workspace`.
