# CLAUDE.md — agent guide for the Gregale platform

Scale-to-zero FaaS on Firecracker microVMs, deployable on any bare-metal x86_64
control-plane node. Customer apps park as snapshots on disk. The <350 ms p95
target covers the platform snapshot restore interval on the reference SSD node;
it excludes Cloudflare, public-network distance, proxying, and app execution.
Gregale runs a single control-plane node today; the architecture
targets a multi-host control plane (see `docs/scale_out_and_workload_classes.md`
and the Tier A ADRs). The original Hetzner EX44 is one such deployment — not a
hard requirement.

## Source of truth (in order)

1. `docs/faas_implementation_spec.md` — THE spec. Section refs below (§) point here.
2. `docs/adr/` — decisions made after the spec. ADR-001..010 are inlined in spec §3.
3. `ex44_faas_financial_model.xlsx` — business numbers. Never contradict it in code or docs.

Any deviation from the spec requires a new ADR in `docs/adr/` (format: §3). Do not
silently "improve" the architecture — several designs below look simplifiable and are not.

## Commands

```
make manifest-ansible MANIFEST=deploy/manifest/splitbox.yaml
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini bootstrap-control-plane
make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini bootstrap-compute
make test           # unit tests, must pass on any machine, no KVM needed
make test-changed   # vet + test only what your diff affects (ci-light's selection); use while iterating
make test-metal     # integration tests tagged //go:build metal — needs KVM + root
make leakcheck      # asserts zero leaked netns/TAPs/jail uids/cgroups after tests
make lint           # golangci-lint + custom checks (see Conventions)
make lint-changed   # golangci-lint only the packages your diff touches + teststorecheck; use before a PR
make migrations-land # branch adds migrations and main moved: merge main, re-version, regen schema.sql + sqlc
make native-m9-acceptance # guarded two-node failure-safe acceptance on native x86_64
```

Go 1.26.12 (the version pinned by `go.mod`). One binary per `cmd/` dir. If a
change touches VM lifecycle, run `test-metal` and `leakcheck` before calling it
done. Metal and snapshot acceptance is supported only on the dedicated native
x86_64 Linux KVM hosts; macOS and nested virtualization are not supported
acceptance environments.

## Repo map

```
cmd/{apid,gatewayd-public,gatewayd-internal,schedd,vmmd,builderd,imaged,meterd,gregale}   daemons + CLI (Go)
pkg/{api,state,fcvm,netns,oci,rootfs,meter,billing,wire,apid}   shared libs
pkg/apid/apidserver   the apid server (ADR-982); cmd/apid/main.go only calls apidserver.Main
pkg/apid/<domain>     apid code lifted out of the server (ADR-982): httpkit, durable, object, receivers
pkg/api/limits.go     EVERY plan quota/limit lives in this one table — never inline a limit
guest/init            static Go PID1 inside every microVM
guest/runners/{node22,python312}                              function runner shims
images/               Dockerfiles for base/runner/builder images
migrations/           goose, legacy 1–590 then UTC timestamp IDs, append-only
deploy/{ansible,systemd,nftables}
docs/adr/
```

## Component ownership (do not blur these)

- `schedd` is the ONLY writer to `instances` and owner of the state machine (§6).
- `apid` is the ONLY writer to customer-intent tables (apps, deployments, domains).
- `vmmd` is the ONLY component that touches firecracker/jailer, and the only root one.
- `gatewayd-public` is the ONLY public listener on a node (plain-HTTP edge
  behind the upstream Caddy/Cloudflare TLS boundary; introduced by the Tier A7
  split, ADR-070). `gatewayd-internal` is the
  routing + wake + proxy daemon that listens on a unix socket on the
  node and is reached only by `gatewayd-public`. The legacy monolithic
  `gatewayd` daemon was removed in PR-A (Tier A7 ship). Cross-node
  HA is achieved by having N nodes each with one `gatewayd-public` in
  front of their local `gatewayd-internal` set — NOT by having multiple
  public listeners on one node. Database nodes (ADR-1027) run no app VMs
  and their one public listener is `pgproxyd`. The customer-mail relay's
  inbound bounce MX (Postfix :25 on the customer-mail IPs only, bounce
  addresses only) is the one mail exception (ADR-20261209094951).
- Components talk via Postgres rows + `pg_notify`, or gRPC on unix sockets in /run/faas/.
  Never add a direct call that bypasses an owner (e.g. apid must not call vmmd).

## Invariants — enforce with property-based tests, never delete (§6.2)

1. ≤ `max_concurrency(plan)` + `RolloutConcurrencyGrant` instances of an app in
   {WAKING, COLD_BOOTING, RUNNING}. The grant (ADR-199) is 1 and applies ONLY
   while a second deployment is coming up alongside the one already serving —
   a traffic split, a canary overlap or a release staged with `--no-traffic`
   (ADR-20261031105227). Steady state is still `max_concurrency`.
2. Σ(ram_mb + 8) over live instances ≤ 47,600 MB (85% of 56 GB tenant budget).
   Under measured admission (ADR-909, schedd's default) a node's measured memory
   ≤ 47,600 MB and Σ(ram_mb + 8) ≤ 2.5× that (ADR-909 amendment 3), with
   eviction above the ceiling.
3. An app always has a live snapshot OR a cold-bootable rootfs — never neither.
4. A parked app consumes zero resident RAM (its cgroup must be gone).
5. Two instances restored from one snapshot never share IP, netns, jail uid, or RNG stream.

## Things that look wrong but are load-bearing — DO NOT "fix"

- **Two-drive rootfs** (§4.6): drive0 = shared read-only base, drive1 = per-app layer,
  overlayfs in guest-init. Flattening to one rootfs per app duplicates ~150 MB of base
  per app and breaks the 130 MB/sandbox disk economics. Never flatten.
- **Identical inner network world** (ADR-009): every guest is 10.0.0.2/30 behind tap0
  inside its own netns. This is what lets one snapshot restore as N instances. Per-VM
  guest IPs would break snapshot reuse.
- **Builds run inside ephemeral builder microVMs** (ADR-003), never in host containers,
  never with host docker/buildkit. The VM boundary IS the resource cap and the sandbox.
- **Cold boot must always work** (ADR-005): snapshots are cache, not truth. Snapshots are
  pinned to the Firecracker version that made them (`snapshots.fc_version`); on FC
  upgrade they go stale and apps lazily re-snapshot via cold boot. They restore
  only on a node whose CPU can carry them (`snapshots.cpu_template`/`cpu_model`,
  ADR-20261024225612). Never make wake depend on a snapshot existing.
- **Billing uses plan RAM + 8 MB per running second** (§4.7), not sampled RSS. Sampled
  RSS is telemetry only. Customers get predictable bills; the model's math depends on it.
- **Builder slots**: each compute node runs the guaranteed slots it is provisioned with
  (manifest `builder_reserved_slots` → `FAAS_BUILDER_RESERVED_SLOTS`, default 1; ADR-20261118154632
  amendment 1) in `faas-cp-build.slice`, which node_join sizes for them together with the
  tenant fence; one more opportunistic slot only when tenant residency < 60% and the slice has
  room. Builds never outrank tenant wakes. With `builder_elastic_slots` on each node runs those
  reserved slots plus borrowed ones in `faas-borrowed.slice` that give their memory back to
  tenants (builderd at 85%, vmmd at 92% of the tenant fence).

## Hard limits (source: financial model §1 as amended by the Oct 2026 COGS report, ADR-1430; encoded in pkg/api/limits.go)

Plans (deployed/concurrent/RAM MB/GB-h): Free 1/1/256/20 · Hobby 5/2/512/200 ·
Pro 25/5/1024/1000 · Scale 100/20/2048/3000. Overage $0.05/GB-h (USD, ADR-20261107192333). Source tarball ≤100 MB
(≤250 MB Pro+). App layer ≤256 MB/512 MB/1 GB/2 GB by plan. Build VM: 2 vCPU, 2048 MB,
15 min (ADR-791). Idle timeouts: 60/60/300/600 s by plan (functions default to 30 s on every plan, ADR-974; spec §4.3). RAM admission ceiling: 47,600 MB.
Fleet snapshot average target: 130 MB — `snapshot_fleet_avg_mb` alerts at 160.
Cron limits: Free 1/app 1/acct, at most hourly (`CronMaxRunsPerHour`, ADR-20261130160000) · Hobby 5/app 10/acct · Pro 20/app 50/acct · Scale 100/app 500/acct (`cron_limit_per_app`, `cron_limit_per_account` in pkg/api/limits.go).

## Conventions

- Errors: wrap with `%w` + operation context. API errors: RFC 7807, stable `code`,
  limit errors include limit + observed value + docs URL.
- Money: integer cents/millicents. Floats near money fail review.
- SQL via sqlc only; no string-built queries. Every state column has a CHECK.
- Handlers ≤ 50 lines — extract. Table-driven tests. No global state except wiring.
- New apid code goes in a `pkg/apid/<domain>` package (ADR-982); `pkg/apid/apidserver`
  keeps wiring, the route table and middleware.
- Logs: `slog` JSON. Metrics: Prometheus, names as specced in §12 — dashboards depend
  on exact names (`gateway_wake_latency_seconds`, `snapshot_fleet_avg_mb`, …).
- Never log secret values; env secrets are sealed at rest (gap G2 lean, §17).
- Units release independently, so release N runs beside N-1 (docs/release-compatibility.md).
  Remove a proto RPC/field only after a release that deprecated it; new pkg/api guest JSON
  keys are `omitempty`; new migrations are expand/contract and start with
  `SET LOCAL lock_timeout = '5s';` before touching an existing table. CI enforces these
  (`make version-skew-check`, `make migration-lint`). Deploy order: data → control plane →
  edge/node → runtime.

## Security rules (ship-blocking, §11)

- cgroups v2 only; host `unprivileged_userns_clone=0`; nothing runs as root except vmmd.
- Every VM via jailer: unique uid/gid (20000–29999), chroot, seccomp, cgroup scope
  `memory.max = plan + 8 MB + VMM headroom (RAM/32, at least 24 MB)` (`api.AppVMMemoryMaxMB`, ADR-20261116191801;
  admission and billing stay at plan + 8 MB).
- Tenant egress: deny 25/465/587, deny RFC1918 + link-local + metadata ranges.
- No shared host directories with guests — block devices only. virtio-rng always attached.
- Post-restore resume hook must re-seed entropy + step clock before readiness (test V6).
- Only migrations run as the schema owner `faas`. Daemons log in as `faas_runtime` members
  (`FAAS_DB_ROLE`): row DML only — never grant them DDL, TRUNCATE or ledger writes (ADR-20261023104734).

## Workflow

- Use the current acceptance gates in spec §14 and `docs/STATUS.md`. Milestone
  labels are historical context; a feature is not complete until its current
  capability, operational, and recovery evidence is green.
- Draft PRs run no CI, and their checks show as skipped, not passed. Run `make test-changed` and
  `make lint-changed`, then mark the PR ready (`gh pr ready`) to start CI.
- Small PRs (reviewable in ~10 min). PR description names the milestone; architecture
  changes name an ADR. New quota/limit → add to `pkg/api/limits.go` + docs, never inline.
- A GA customer feature also gets a journey in `tests/journeys` (black-box, CLI and
  public URLs against a deployed Gregale; `scripts/e2e-journeys.sh`). To check the
  deployed product end to end, run the suite instead of hand-testing on prod.
- **Never push directly to `main`.** All changes land via a PR (squash-merge from a
  feature branch). Dependabot and humans alike; the
  `.github/workflows/no-direct-push.yml` guard fires on `push` events without an
  associated PR and fails fast. Repo-level branch protection (Settings → Branches →
  main → "Require a pull request before merging") is the load-bearing enforcement;
  the workflow guard is a visible tripwire, not the primary gate.
- Open gaps live in §17 (G1–G7) with decided leans and deadlines; validation experiments
  in Appendix D (V1–V10). Check both before designing something "new" — it may already
  have a decided lean.

## Gotchas

- Firecracker snapshot restore is slow on cgroups v1 hosts — we require v2; don't waste
  time debugging restore latency on a v1 dev box.
- `test-metal` needs /dev/kvm and root for netns/jailer; standard CI runners: check KVM
  availability before assuming.
- Restored guests wake with stale clocks and duplicated RNG state — the resume hook
  (guest-init) handles it; if wake tests flake on TLS/UUID collisions, that hook broke.
- Jailer chroots live in tmpfs (`/srv/fc/jail`) — anything written there by mistake
  disappears on reboot and eats RAM until then.
- The gateway holds requests during wake (queue cap 512/30 s). Load tests that fire
  before readiness are testing the queue, not the app.
- apidserver's tests compile as two units: the package with its internal tests, and the
  external `apidserver_test` package. Prefer `make test-apid [RUN='^TestX'] [RACE=1]` to a
  bare `go test`: it adds CI's `-c=1 -dwarf=false` for apidserver and `GOMEMLIMIT=6GiB`,
  which holds a `-race` build near 3 GB RSS (a bare `go test -race` peaks near 4 GB).
  Write new apid tests in `package apidserver_test` and reach internals through
  `export_test.go`, because internal tests grow the larger of the two compiles (`pkg/sched` is
  split the same way: new sched tests go in `package sched_test`). Run these builds
  one at a time, type-check with `go vet ./pkg/apid/apidserver` while iterating, and keep
  the default shared GOCACHE: per-job private caches grow to ~11 GB each and have filled
  developer disks. Never run `go clean -cache` on it: other sessions' builds fail mid-run and
  everyone rebuilds cold. When the disk fills, run `make clean-tmp` (it removes go-build work
  dirs that killed builds left in $TMPDIR) and ask before clearing the cache. `cmd/gregale`'s
  tests are split the same way: new CLI tests go in `package main_test` (they call `main.Run`
  and reach internals through `cmd/gregale/export_test.go`).
- The shared GOCACHE stores a full copy of the dependency graph per toolchain, GOOS/GOARCH,
  flag set and (without `-trimpath`) checkout directory. Every local compile uses the
  Makefile's `GO_DEV_GOFLAGS` (`-trimpath`, no DWARF): make targets pass it, and `make go-env`
  (once per machine, owner's call) makes it the default for bare `go`, gopls and
  golangci-lint. Don't export `GOTOOLCHAIN` or `GOFLAGS` in a session; type-check Linux-only
  code with `GOOS=linux GOARCH=amd64`, never the host arch. Find source files relative to
  the package directory (go test's working directory) or with `e2etest.CallerDir`, not
  `runtime.Caller(0)` (`make trimpath-check`).
- Test fakes must not embed `state.Store`, `*state.MemStore` or `*state.PgStore`: Go generates
  a wrapper per promoted method for every such type (~3,000 for the concrete stores, ~80 MB of
  compiler memory each; this was most of apidserver's test-compile memory). Keep the store in a
  named field (`MemStore *state.MemStore`), define only the overrides, and pass
  `statetest.NewMem(fake)` (or `NewPg`, `NewStore`) where a store is needed. Overriding a method
  for the first time needs a dispatch method in `pkg/state/statetest/dispatch.go`; the
  constructor panics with that instruction if it is missing.
- A fake that adds a capability `MemStore` lacks (an optional store interface) follows the same
  rule. Look the capability up with `optional.As[T](store)` (`pkg/state/optional`) instead of
  `store.(T)`: it also finds the fake behind the wrapper. The fake must implement all of `T`.
- Test code must not declare its own interface that embeds `state.Store` (named or as a literal
  parameter type): the compiler generates a wrapper for every method of every interface a package
  declares and converts to, ~10 MB per Store-sized interface. In `pkg/state` contract tests, alias
  the shared one (`type fooTestStore = contractTestStore`) and add any new optional store
  interface to `contractTestStore`. `scripts/ci/teststorecheck` (ci-light, `make lint-changed`)
  fails a change that adds either kind; a fake that must keep an embedding, because code outside
  apid type-asserts the optional interface it adds, marks the field
  `// teststorecheck:allow <reason>`.
- No code, production included, may embed `state.Store` in an unnamed interface
  (`s.store.(interface{ state.Store; ... })`): the compiler spells the full method list out in
  every wrapper symbol, over 1 GB of archive each. List the methods needed or name the type;
  `teststorecheck` fails new ones.
