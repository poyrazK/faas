# Run lifecycle functional acceptance — 2026-12-10

**Result: passed with Firecracker/jailer 1.17.0; failed with 1.10.0 (jailer
`/dev/userfaultfd` panic). Native qualification and runtime release
eligibility remain open.**

`scripts/ci/run-run-lifecycle-acceptance.sh`, cohort `baseline`, on exact
source `34215318acef42bc41c26a107e9ee32c48f2a41f`, Go 1.26.11, guest kernel
6.1.155. The host is the AWS EC2 nested-KVM test box (`m7i-flex.xlarge`,
host kernel 7.0.0-1021-aws, `systemd-detect-virt` = `amazon`). This is
real-KVM functional evidence, like the
[2026-11-13 run](../20261113-run-lifecycle/README.md); it does not satisfy
the bare-metal requirement of `vmmd run-release preflight`.

| Check | Firecracker 1.17.0 | Firecracker 1.10.0 |
| --- | --- | --- |
| `TestSourceRunLifecycleMetal` (Node 24 standard cold boots) | All 11 scenarios passed; 65.6 s | 2 passed, then `fresh_guest_and_network_isolation` failed |
| `TestImageRunsMetal`, `TestImageRunProcessMetal` | Passed | not reached |
| `TestInteractiveImageRunMetal` (pipes, tty, disconnect cancels) | Passed | not reached |
| Liveness/subscription and image-materialization regressions | Passed | Passed |
| Final physical leakcheck | OK | — |

The 1.17.0 scenarios: result/artifact/usage, apid restart replays the
receipt, fresh guest and network isolation, guest error is terminal, bounded
output, running cancel tears down, deadline does not extend, queued expiry
never dispatches, schedd and vmmd restarts never re-execute running work,
payload erasure with a single usage entry.

The 1.10.0 failure: the restore path's jailer panicked with `Failed to change
owner for /dev/userfaultfd: No such file or directory`, so the run reached
`timed_out` ("execution deadline elapsed during restore"). The host has
`/dev/userfaultfd` (misc 10:257, `CONFIG_USERFAULTFD=y`). Production pins
Firecracker 1.17.0 (`deploy/firecracker/patches/v1.17.0`), and the
2026-11-13 run used 1.7.0, so this affects only hosts running a 1.10 jailer.
Pin acceptance hosts to the release's Firecracker version.

## Native-recovery and template-clones cohorts (Firecracker 1.17.0)

| Cohort, source | Result |
| --- | --- |
| `native-recovery`, `34215318ac` | `TestSourceNativeRecoveryMetal` 10/10 and `TestSourceWarmRestoreOOMMetal` 7/7 passed; `TestSourceTemplateClonesMetal/four_live_clones_are_isolated` failed: the test still expected `memory.max` = billable RAM, while #7440 (ADR-20261116191801) adds the VMM headroom. Fixed in the test (`api.AppVMMemoryMaxMB`). |
| `template-clones` (non-native), test fix only | `automatic_capture_and_publication` and `payload_free_capture` failed: "template publication requires a bounded native artifact". Since #7339 a snapshot drive reaches storage wrapped as `storage.DriveDeltaSource`, which the execution template store refused. Fixed in `pkg/fcvm/execution_template_storage.go` (store the complete drive) with a unit test. |
| `template-clones`, both fixes (`0642620d95`) | `TestSourceTemplateClonesMetal` 9/9 and `TestSourceWarmRestoreOOMMetal` 7/7 passed; leakcheck OK |

The box's operator PostgreSQL file `/etc/faas/e2e-acceptance.env` was empty;
both runs used a throwaway PostgreSQL instead, and the file was restored.

Still required before `FAAS_EXECUTION_API_ENABLED=1` on production: the
native-recovery and template/clone cohorts on a non-virtualized host, a
`gregale.run-native-recovery-summary/v1` summary with measured release
artifact hashes, a passing `vmmd run-release preflight`, approved runtime
provenance, and ADR-171 billing/retention approval (the ADR is `proposed`).
