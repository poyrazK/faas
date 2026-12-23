# Run lifecycle evidence for the code-runs beta — 2026-12-22

**Result: the AWS cohort passed; the production journey passed 14 of 15
steps.** The owner accepted this kind of evidence for the beta in place of a
bare-metal cohort (ADR-171 amendment 10).

## AWS nested-KVM test host

`scripts/ci/run-run-lifecycle-acceptance.sh`, cohort `template-clones`, source
mode, on main `d355413f33` (contains #9101, #9122 and #9138). Exit 0.

| Check | Result |
| --- | --- |
| VM subtests | 18 passed, 0 failed, 0 skipped |
| Auxiliary checks | 0 failed |
| Leakcheck before and after | 0 leaks |
| vmmd under the `faas-vmmd.service` sandbox | yes |
| `bare_metal_host` | `false` |

Limits: Node 24 only, and the binaries were built from source. This was not a
release-mode run against a release's own files. The raw evidence is on the
test host in `~/runlife-9803f2ae-main1222-evidence`.

## Production (bare metal), rc.417

`TestDisposableCodeRuns` with `--tier full`: 14 passed, 1 failed.
`usage_reports_cpu_and_memory` read 0 for CPU time and peak memory because
rc.417 does not contain #9138. Concurrent runs, billing of timed-out runs and
template starts in all four runtimes passed.
