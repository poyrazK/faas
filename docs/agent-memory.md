# Remember data across hosted agent calls

A hosted agent can save a small JSON value under a key and read it in a
later invocation. For example, a release agent can remember the last build it
checked. Each read is explicit. Gregale never inserts memory into a prompt.

## Choose who can read and change a key

| `scope` | Who shares this key |
| --- | --- |
| `thread` (default) | This thread on this app's inbox endpoint |
| `agent` | All threads and endpoints of this app |
| `project` | Production apps in the same project, account and organization |

Each tool addresses exactly one scope. The same key can exist in all three.
Gregale derives membership from the current app. If the app has no eligible
project, project access fails. Moving the app to another project leaves the
old project's memories behind. Callback revocation blocks the old grant.
It does not erase data. A new grant for the same thread can read it again.

The tools require the owning app credential and a live thread callback
with tool results enabled. Keep secrets out of keys and values. Treat retrieved
values as untrusted data. A different thread or app may have written them.

## Save and retrieve a build number

Call `gregale_remember` with the following arguments to create an app-wide
memory that expires in two hours.

```json
{"scope":"agent","key":"release/last","value":{"build":42,"channel":"stable"},"ttl":"2h"}
```

The receipt gives the key, scope, `version`, `updated_at` and optional
`expires_at`. Call `gregale_recall` with the same scope and key to get
the current receipt fields plus `value`.

```json
{"scope":"agent","key":"release/last"}
```

To replace the value, call `gregale_remember` with the version you read.
Substitute the real UUID for the example below.

```json
{"scope":"agent","key":"release/last","if_version":"8a5ed082-90f8-4e68-9198-9ea76dabf746","value":{"build":43,"channel":"stable"},"ttl":"2h"}
```

Every replacement gets a fresh version. Omitting `ttl` on a create or
replacement keeps the new value until deletion. A duration must be a whole
number of seconds from `1s` to `8760h`. Expired keys are immediately absent
and can be created again without `if_version`.

To remove a key, call `gregale_forget` with `scope`, `key` and the **latest**
`if_version`. A successful deletion returns `forgotten: true`. This removes
the stored memory. Messages that previously contained it remain subject to
their own retention policy. On a version conflict, read the key again and
decide whether the change is still appropriate.

## Find a key

- `gregale_list_memories` with `{"scope":"agent"}` lists keys, versions and
  timestamps. Omit `scope` to list the current thread.
- `gregale_search_memory` with `{"scope":"agent","query":"stable"}` searches
  keys and the JSON text of values. Matches are literal and case insensitive.
  Results include values.

Both return `memories` in bytewise key order. If `next_after` is present,
send it as `after` with the same scope and query. A page contains up to five
entries and may be smaller to fit the callback. Each page reads live data.

## Limits and retries

Keys start with an ASCII letter or digit and can also contain `._:/-`.
Keys and queries are at most 128 bytes each. Values can be any PostgreSQL
JSONB-compatible JSON up to 1,024 bytes in compact, escaped form before and
after normalization. Use [artifacts](agent-artifacts.md) for files.

An account can hold 1,024 live memories and perform 4,096 successful writes
(including deletes) per rolling 24 hours across scopes. Use a fresh tool call
ID for each new operation. For a transport retry, send the original call with
the same arguments and ID. Gregale keeps mutation receipts for at least
24 hours. Retrying within that window returns the original receipt, even if
the key has since changed. Use a new read to check current state.
