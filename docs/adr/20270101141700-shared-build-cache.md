# ADR-20270101141700 · Shared build cache: build results shared by sandboxes, CI and laptops

- **Status:** accepted for build (owner, 2027-01-01; tools besides Turborepo
  2027-01-02); internal, off
- **Date:** 2027-01-01
- **Builds on:** ADR-20261208082038 (sandbox key scopes, the same scope
  pattern), ADR-20261127120000 amendment 1 (apid files in artifact storage)

## Context

A task that one machine finished is run again by every other machine: each CI
job, each new sandbox of an agent, each laptop. Build tools solve this with a
remote cache, and Gregale has none to offer.

We measured the gain on production before building, in new 4 GB sandboxes with
one changed file:

| Project | Without | With a shared cache |
|---|---|---|
| Payload CMS, 43 Turborepo tasks, a leaf package edited | 214 s | 8.5 s |
| Payload CMS, the shared `ui` package edited | 219 s | 110 s |
| Turborepo's small example | 30 s | 24 s |
| bat (Rust, sccache) | 89 s | 49 s |
| ripgrep (Rust, sccache) | 124 s | 88 s |

Build times exclude the install, which was 68 s for Payload. The gain is large
where a task graph skips whole packages, and below 2x for a compiler cache.
Payload's whole cache was 12 MB.

## Decision

1. **Turborepo first.** apid serves Turborepo's remote cache protocol (v8)
   under `/v1/build-cache/turbo`. A build sets `TURBO_API`, `TURBO_TEAM` (any
   value; ignored) and `TURBO_TOKEN`, a Gregale API key. Nothing in the
   repository changes.

   **Then the other tools.** `/v1/build-cache/{tool}/{key}` serves every tool
   whose remote cache is a GET and a PUT of one file per key, over the same
   index (`build_cache_entries.tool`), so the same key in two tools is two
   entries:

   | Tool | How it connects |
   |---|---|
   | Nx | its self-hosted cache API; `v1/cache/` is dropped from the key |
   | sccache (Rust, C, C++) | WebDAV. It looks for and makes folders first (`PROPFIND`, `MKCOL`); the cache has none, so every folder exists. Its start-up check file is answered, not stored |
   | ccache (C, C++) | HTTP storage with a bearer token |
   | Gradle | its HTTP build cache, which only knows Basic authentication: the API key is the password, accepted on these routes alone |
   | Bazel | `--remote_cache` over HTTP, keys `ac/…` and `cas/…` |
   | Go | `GOCACHEPROG="gregale build cache go"`, a helper in the CLI |

   Go has no HTTP protocol, so the helper keeps files on disk, asks the cache
   only for what the disk lacks, checks each download against its SHA-256,
   uploads in the background and waits for the uploads when the build ends (2
   minutes at most). After three failures in a row it stops asking. Many of
   Go's files are empty; such an entry is a row without a stored file.
2. **One cache per account.** The key's account owns the entries. No entry is
   ever shared between accounts, and the same hash in two accounts is two
   files.
3. **Two scopes.** `build_cache:read` and `build_cache:write` reach only these
   routes. Whoever can write an entry decides what later builds ship, so
   `deploy:write` does not include it, and pull requests should get a read
   key. Turborepo's own artifact signatures work: the cache stores and returns
   `x-artifact-tag` unread.
4. **A cache, not storage.** Hobby holds 5 GB, Pro 25 GB and Scale 100 GB;
   Free has none. Past that the least recently used entries go, in the
   transaction that adds the new one, so an account is never over its size and
   a full cache never fails a build. An entry nobody read for 14 days goes
   too. There is no overage and no price in this version. At about $10 per
   TB-month of storage a full Scale cache costs Gregale about $1 a month.
5. **Files in artifact storage, the index in Postgres.** A file is stored once
   under `build-cache/<account>/<entry>`, never overwritten. The entry's row is
   written before the upload and made live after it, so a crash at any point
   leaves a row that names the file to delete. A removed entry's file stays
   for 15 minutes, longer than a download may take. The tables have no foreign
   key to `accounts`: the rows must outlive a deleted account until the sweep
   has deleted its files.
6. **Its own request budget.** One build of a large repository asks for
   hundreds of entries in seconds. These requests draw on 12,000 a minute for
   the account instead of the plan's API budget, which the deploy after the
   build needs. Concurrent transfers are bounded per account (64) and
   per process (256).
7. **A build never depends on it.** A file that is missing from storage is a
   miss and drops its entry. A miss is a plain 404 and is not recorded among
   the account's API errors.
8. **It shows what it saves.** `GET /v1/build-cache` and
   `gregale build-cache status` report the size, the hit rate and the time the
   cached tasks took when they ran. Counts are collected in memory and written
   every 5 seconds; a crash loses at most that.

## Consequences

- An entry is at most 100 MB, the largest request Cloudflare passes to the
  API. Direct uploads to storage would lift this.
- Transfers pass through apid. 256 at once per process is the bound; if the
  cache becomes busy, signed storage URLs take the bytes off apid.
- Download traffic is counted but not limited beyond the request budget.
- `time saved` trusts the duration the uploader sent and adds up tasks that
  would have run in parallel, so it is task time, not waiting time. Only
  Turborepo sends it.
- Bazel may find an action whose files were evicted. It then runs the action
  again (`--experimental_remote_cache_eviction_retries`, on by default).
- Compiler caches save less than task caches, below 2x in our Rust
  measurements above, and use many more requests.
- Deploys on Gregale do not use the cache: a builder VM holds no API key.
- A saved copy of main (a sandbox checkpoint) measured faster still, 6.6 s
  against 8.5 s and without the install, but only helps sandboxes. It can come
  later and does not replace this.

## Rollout

The `build-cache` capability is `internal` and off. Before it is turned on for
anyone: release, run each tool against production with a read and a write key,
and add a journey.
