# ADR-20261029121500: Pull request CI runs only the light tier

- **Status:** accepted
- **Date:** 2026-10-29
- **Owner:** CI maintainers
- **Amends:** ADR-20261020160744 (decision 4, "Every pull request reports its blast radius")
- **Decision:** A pull request push runs ci-light's required checks plus only the suites whose own files it changes. Suites that no merge rule requires leave the every-PR path; the nightly mega tier (`ci.yml`) runs every one of them in full. Merges to `main` gain no new work.
  - `blast-radius.yml` runs only on a pull request labelled `blast-radius`. Locally: `python3 scripts/ci/blast_radius.py --base origin/main`.
  - `e2e-general.yml` runs only on a pull request labelled `e2e-general`, or by dispatch. Never on merges to `main`. Its tests already run nightly in `ci.yml`'s e2e shards (`scripts/ci/e2eshard` partitions every `cmd/e2e` test).
  - `service-binding SDK contract` and `managed storage Node starter` move out of `ci-light.yml` into their own workflows with `pull_request` path filters. `ci.yml` calls both nightly.
  - `function-backends.yml` matches only function-specific files (`*function*` in `pkg/state`, `pkg/sched`, `pkg/fcvm`, `pkg/vmmdgrpc`, `pkg/imaged` and `migrations`, plus its own packages and fixtures). It no longer matches whole shared packages, `go.mod` or the `Makefile`. `ci.yml` calls it nightly.
  - `codeql.yml` runs nightly instead of on every push to `main`.
- **Why:** On 2026-10-29 the hosted pool sat at its 40-concurrent-job cap from 08:30 to 11:15 UTC with about 270 jobs queued across 148 open pull requests. PR jobs waited 13 minutes to start at p50, 31 at p90 and 62 at most. Main's own build fix (#5860) waited more than 50 minutes for a runner. Over 15 hours, pull request events used about 72% of runner minutes, and each push cost about 110–130 job-minutes. The ruleset requires only six ci-light checks (`docs/ci-required-checks.md`); the advisory suites were about two-thirds of PR minutes:

  | Suite | Job-minutes per run | Ran on |
  |---|---|---|
  | e2e-general (3 legs) | 27 | every Go change |
  | function-backends | 22 | 53 of 93 pushes |
  | storage-node-starter (in ci-light) | ~11 | every push and merge |
  | blast-radius | 9 | every push |
  | service-binding contract (in ci-light) | ~3 | every push and merge |
  | codeql on `main` | 28, 31 of 33 cancelled | every merge |

  These cuts take about 35–40% off total runner minutes. They take a typical PR push from about 120 job-minutes to about 60.
- **Consequences:**
  - A regression that only these suites catch shows up the next night instead of before merge, unless the author labels the PR or the change touches the suite's own files. Label `e2e-general` on gateway, routing and daemon-wiring changes. #4153, a gateway that refused every public request, is the class this suite exists for.
  - The blast-radius sticky comment appears only on labelled PRs.
  - CodeQL findings surface up to a day later.
  - Required checks are unchanged. Both new workflows are advisory and keep their job names.
- **Rejected alternatives:**
  - **Run e2e-general on every merge to `main`.** The owner rejected it: merges must not carry extra load, and every merge would compete with PR runs for the same 40 slots.
  - **Make the advisory suites required.** That would put more work on every PR, not less.
  - **Self-hosted runners for PR CI.** The only self-hosted runners are the production control-plane hosts, and heavy work there is ruled out.

## Amendment 1 (2026-12-23): quiet suites leave pull requests

- **Decision:**
  - `deploy-config.yml`, `guest-init-stability.yml` and `internal-hosting-worker.yml` no longer run on pull requests. Nightly runs cover all three: `ci.yml` calls `deploy-config.yml` and `internal-hosting-worker.yml` as their own jobs, and `guest-init-stability.yml` has its own schedule. `ci.yml`'s checks and lint jobs also hold the deploy-config gates, but skipped them every night from 2026-12-17 to 2026-12-22 because an earlier step failed. `internal-hosting-worker.yml` also keeps its path-filtered run on merges to `main`.
  - `edge-store.yml` skips changes that touch only tests, commands other than `gatewayd-public`, `sdk/` or `scripts/`. `ci.yml` now calls it nightly.
  - `service-binding-contract.yml` matches the Go SDK, the shared binding contracts and the Node and Python files with `binding` in their name, not all of `sdk/`, `api/openapi.yaml` or `pkg/api/limits.go`. `sdk-mirror.yml` still builds every SDK a pull request changes and now compiles the Node SDK's tests. ci-light's codegen job checks the binding schema snapshot and the shared limits on every push (seconds).
  - `sdk-mirror.yml` ignores `docs/customer-pages.json` on pull requests. Merges to `main` still rebuild the trees when it changes.
- **Why:** on 2026-12-22 PR jobs waited 27 minutes for a runner at p50. From 2026-12-15 to 2026-12-22 the first three suites passed 1,121 pull request runs and failed none; the other three failed 6 of 2,773 finished runs. All six are advisory.
- **Consequences:** a break only these suites catch shows up the next night. A release can be cut before then, so dispatch `deploy-config.yml` on a branch that changes `deploy/ansible`, the Prometheus rules or the nftables renderers. Nothing notifies anyone when a nightly run fails.

## Amendment 2 (2026-12-23): merges to `main` run no CI

- **Decision (owner):** CI runs on pull requests only, for now. Amends amendment 1's push run of `internal-hosting-worker.yml`.
  - `ci-light.yml` drops its push trigger. `cancel-conflicted-pr-runs.yml`, a seconds-long job that already runs on every merge, calls `scripts/ci/warm_main_caches.py`: it dispatches one ci-light run on `main` when a cache pull requests restore is missing for the day and `go.sum`, at most one per three hours. A cache is saved only after its warm step, or its whole job, succeeded, because a key cannot be overwritten.
  - `internal-hosting-worker.yml` and `profiling-native.yml` drop their push triggers. The first runs nightly; the second runs on dispatch.
  - `images.yml` still publishes on push but no longer runs `runtime source contract` there. Pull requests run it for more packages: the ones that carry the source artifact between `pkg/rootfs` and `pkg/imaged`.
  - `tested_tree.py` considers every merge since the commit production last took, not only the released one, because `main` no longer tests the merges in between.
  - `release-units.yml` uploads `shipped-tree-failed-<commit>` when a release fails its own tests, and `cap_past_red_light.py` moves past that commit as it does past a red light run.
  - Workflows that ship or guard keep their push triggers: `release-units.yml`, `images.yml`, `sdk-mirror.yml`, `mcp-registry-publish.yml`, `no-direct-push.yml`, `cancel-conflicted-pr-runs.yml` and `release.yml` (tags).
- **Why:** on 2026-12-22 ci-light on `main` used 40 runner-hours, and 51 of its 74 runs were cancelled by the next merge. It failed once in 172 finished runs from 2026-12-15 to 2026-12-22. All 14 finished push runs of `profiling-native.yml` that day were cancelled.
- **Consequences:**
  - Two pull requests that pass alone and break together are caught by `release-units.yml` before a unit release ships, but without PostgreSQL tests; those wait for the nightly run. A full release (tag) runs no such test.
  - `deploy_preflight.py`'s `main` check and `unit_watch.py` read push runs of ci-light. They find none and treat that as "has not failed", so the watch no longer rolls back on a red `main`. The code stays, so restoring the push trigger restores the signal.
  - The function source-artifact smoke no longer runs for a change to a package outside its pull request filter; the nightly suite runs those packages' tests.
- **Rejected:** a cron for the cache run. This repository's scheduled runs started five to eight hours late every day from 2026-12-17 to 2026-12-22.

## Amendment 3 (2026-12-24): more suites leave pull requests, and the cache fits its budget

- **Decision:**
  - `ci-light.yml` loses `workflow_dispatch`, so CI runs on pull requests only, as the owner decided in amendment 2. `main-caches.yml` calls it on `main` to save the caches; `warm_main_caches.py` dispatches that file. A guard inside `ci-light.yml` would not do: a skipped job reports success under the required check's name.
  - `mcp-contract.yml` runs only its task-binding checks on pull requests. The management client and starter jobs join the race suites: nightly, by dispatch, or with the label `run-mcp-contract`. `starter` no longer waits for `starter-contracts`, whose timeout skipped it in the 2026-12-23 nightly run.
  - `edge-store.yml` and `ai-sdk-compat.yml` leave pull requests. Both run nightly.
  - The durable entity Go suites move to `durable-entity-go.yml`, which matches their own packages, not `sdk/node/**`. The generated-client drift check stays on `sdk/node/**`. ci-light shard 1 now warns when `cmd/gregale` changes and the generated CLI reference is stale; the Go suite was the only pull request check for it. It does not fail, because one stale merge to `main` would then block every CLI change.
  - The first-preview FastAPI acceptance moves to shard 3 and uses that shard's cache, which holds the package it tests. It no longer runs for `cmd/gregale` changes: its tests are in `pkg/apid/apidserver`, which does not import that command.
  - Only ci-light saves Go caches among the suites that run on hosted runners nightly or per pull request. The others restore the boot-contract family read-only, which is saved on the same runner image. ci-light deletes the large build entries a run did not use before saving (`scripts/ci/trim_go_cache.sh`), and lint entries unused for three days. `main`'s run builds every package first, so those stay cached.
  - Pull request lint skips one linter, `unused`, on `pkg/api`, `pkg/state` and `cmd/gregale`. On a hosted runner it took 320 of 376, 169 of 268 and 97 of 180 seconds. The nightly lint shards, now with a 60-minute limit, run every linter on every package.
- **Why:** measured from 2026-12-23 12:00 UTC for a day, CI used about 390 runner-hours (estimated from half the runs). Dispatched ci-light runs took 15%; 40 of 44 were on feature branches without a pull request. `mcp-contract.yml` took 10%, `durable-entity-developer-workflow.yml` 3.5%, `edge-store.yml` 2%. In the eight days to 2026-12-24 the MCP jobs moved here failed 14 pull request runs and `edge-store.yml` 3 of 1,494. The caches held 11.4 GB against a 10 GB budget, so GitHub evicted `go-lint` and lint ran cold. Shard 3's cache unpacked to 19 GB, of which linting `pkg/apid/apidserver` read at most 3.6 GB. `unused` made one report across 74 failed pull request lint jobs.
- **Consequences:** a break that only a moved suite catches shows up the next night, as does an unused identifier in those three packages, and nothing notifies anyone when a nightly run fails. Label a pull request that changes the MCP client contract or the starters. `ci.yml` can still be dispatched on a branch.

## Amendment 4 (2026-12-25): drafts run no CI, and boot-contract runs when it can matter

- **Decision (owner):**
  - A draft pull request runs no CI job. Every workflow with a `pull_request` trigger starts on `ready_for_review` and skips its jobs on drafts, labelled runs included; `scripts/ci/draft_pr_ci_test.py` fails a workflow that does not.
  - `boot-contract (production config)` runs its tests only when a changed path can affect how apid or imaged boots (`scripts/ci/boot_contract_needed.sh`): the two commands, apid's server and route files, the config renderer and unit packages, `deploy/`, `migrations/` and `go.mod`. Otherwise the job reports success in about a minute. The nightly suite and `main`'s cache run still run it.
- **Why:** from 2026-12-24 18:00 to 2026-12-25 10:00 UTC, drafts used about 40% of pull request runner time, half of it in runs the next push cancelled. `boot-contract` used 9%. In the week to 2026-12-25 it failed 3 of 220 failed ci-light runs and was never the only failing job. The path filter matches 28 of 53 pull requests from that sample.
- **Consequences:**
  - A draft shows skipped checks, which are not a pass. Marking it ready starts the full run. It cannot merge in between: the test shards are a matrix, and a skipped matrix job reports one unexpanded name, so the three required `light: tests (shard N)` contexts stay missing until a real run.
  - Failures show up after the pull request is marked ready, so run `make test-changed` and `make lint-changed` first.
