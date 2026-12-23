# Run release preflight and rollback

Use `vmmd run-release` from the verified candidate release. These local,
read-only commands prepare and check a release; the existing signed installer,
node rollout barriers, runtime admission and qualification still control
activation. Run the checks on every target node with the same environment
that its vmmd unit will use. Hold the existing rollout/drain barrier while
checking and replacing a binary. A saved passing result is not a reusable
enablement token or proof that the fleet installed its readers.

The [2026-11-14 verification](evidence/20261114-run-release-preflight/README.md)
records the Linux build, race regressions, lint and direct CLI checks on the
internal node, including the expected production-preflight hold.

## Code-runs preview gate (legacy producer, ADR-171 amendment 4)

Production compute runs native process recovery off, adopts running VMs and
keeps prepared networks, so code runs use the legacy template producer and
`run-release preflight` below does not apply to them: it accepts only the
native profile. The preview gate is release-mode `template-clones` evidence.

1. From a compute node, copy the release files it runs into one directory as
   regular files, read-only: `/opt/faas/releases/<commit>/bin/{vmmd,
   vmmd-jail-helper,init}`, the kernel named by `release.kernel_digest`
   (`/srv/fc/base/vmlinux-<version>`) as `vmlinux`, the release Firecracker
   (`bin/firecracker-vmm`) as `firecracker`, the installed `jailer`, and the
   signed runner base of every offered runtime as
   `runner-{node22,node24,python312,python313}-amd64.ext4`. Bases are
   generation-addressed: take the generation whose digest the release
   signed (`base/generations/<gen>/runner-<runtime>-amd64.ext4`, cached under
   `/srv/fc/cache`), not the plain `base/runner-<runtime>-amd64.ext4` key.
2. On the acceptance host, from an archive of the release commit, run
   `scripts/ci/run-run-lifecycle-acceptance.sh` with
   `FAAS_RUN_LIFECYCLE_COHORT=template-clones`,
   `FAAS_RUN_LIFECYCLE_RELEASE_DIR=<dir>` and `FAAS_TEST_KERNEL=<dir>/vmlinux`.
   It must exit 0: every template/clone and warm/OOM scenario and one cold
   boot per runtime on its own release base (`TestSourceRuntimeBasesMetal`)
   pass, both leakchecks are clean, and `report.json` names the release
   commit and has `release_binaries: true`.
   The cohort also reruns vmmd's native snapshot opens (`pkg/openat2`,
   `pkg/storage`, `pkg/fcvm`) inside a transient service carrying
   `faas-vmmd.service`'s sandbox (`template-unit-sandbox-checks.jsonl`).
   The rest of the matrix runs vmmd outside its unit, where
   `RestrictSUIDSGID=yes` does not refuse `openat2`; rc.411 crash-looped
   vmmd on bhs-2 on exactly that. If `TestWalkUnderVMMDUnit` logs that
   openat2 passed through the unit's filter, the acceptance host's systemd
   differs from the compute nodes' (255 on production-us) and the run did
   not cover the path vmmd takes there.
3. Check that the cohort ran the release bytes:

   ```sh
   for f in vmmd vmmd-jail-helper init vmlinux firecracker jailer runner-{node22,node24,python312,python313}-amd64.ext4; do
     grep -q "$(sha256sum "$DIR/$f" | cut -d' ' -f1)" "$EVIDENCE/artifacts.sha256" || echo "not tested: $f"
   done
   ```

   No output means every release file was tested.
4. With the owner's approval, set `faas_code_runs_enabled` with
   `faas_execution_template_account_id` and `faas_execution_template_shapes`,
   converge, then run `TestDisposableCodeRuns` against production.

The native preflight below stays the gate for turning on native process
recovery on compute nodes.

## Build the reviewed plan

Obtain candidate and rollback binaries through the normal signed release
installation process. Use reader manifests packaged by releases known to
implement this subcommand. For a newly built compatible release:

```sh
umask 077
/opt/faas/candidate/vmmd run-release capabilities > /var/lib/faas/run-release/candidate-reader.json
/opt/faas/compatible-rollback/vmmd run-release capabilities > /var/lib/faas/run-release/rollback-reader.json
```

Only use `capabilities` on binaries already known to implement it. Do not
probe arbitrary older vmmd binaries: an unknown verb can start their daemon.
A missing or incompatible reader manifest blocks the release. All readers,
including the rollback target, must support launch-owner 3, template-flight 1,
nested runtime authority 2, KVM-only device scope 2 and publication intent 2.
The check binds each declaration to its binary SHA-256. Release authenticity
comes from the signed release bundle and independent operator review.

Prepare a candidate TOML with `native_process_recovery`,
`native_launch_owner_records` and `native_runtime_capture` enabled. Prepare a
separate rollback TOML with `native_runtime_capture = false`, native recovery
and owners still enabled, and all native/resource paths and volatile-write
settings retained. Keep adoption, qualification capture and prepared-network
caching off in this profile. Parse/validation uses vmmd's normal loader and
the supplied deployment environment; keep the candidate and rollback unit
environments consistent with the environment used for this check.

Operator-prepared persistent roots must already exist with their normal
private permissions. The native launch journal may be absent before first
enablement; the tool will not create it or infer older-reader compatibility.

Generate a draft using the actual release paths and qualified source commit:

```sh
/opt/faas/candidate/vmmd run-release prepare \
  --source-commit QUALIFIED_SOURCE_COMMIT \
  --candidate-reader /var/lib/faas/run-release/candidate-reader.json \
  --rollback-binary /opt/faas/compatible-rollback/vmmd \
  --rollback-reader /var/lib/faas/run-release/rollback-reader.json \
  --config /var/lib/faas/run-release/candidate.toml \
  --rollback-config /var/lib/faas/run-release/rollback.toml \
  --artifact-kernel /srv/fc/base/vmlinux \
  --artifact-base /srv/fc/base/runner-node24-amd64.ext4 \
  --artifact-guest_executor /opt/faas/candidate/guest-init \
  --artifact-firecracker /opt/firecracker/firecracker \
  --artifact-jailer /opt/firecracker/jailer \
  --artifact-jail_helper /opt/faas/candidate/vmmd-jail-helper \
  --acceptance /var/lib/faas/run-release/native-summary.json \
  > /var/lib/faas/run-release/plan.json
```

**Code-runs preview exception (ADR-171 amendment 1).** Until bare-metal
qualification exists, the code-runs preview may use a reviewed native-recovery
summary recorded on a nested-KVM host. Add `--evidence-policy
preview-virtualized` to `prepare`; the plan records it and the preflight result
carries a passing `evidence_policy` check marked `PREVIEW EXCEPTION`. Only
`bare_metal_host`, `p0_3_complete`, `runtime_release_eligibility` and the
evidence host's `virtualization` are relaxed; the summary must still pass
functionally on KVM and match the source commit, every release pin, all
required scenarios, the leak exits and the ledger counts, and the **target**
node must still be bare metal. Beta or GA requires a plan without the policy.
The code-runs beta does not use this preflight; its evidence is set by ADR-171
amendment 10.

Build that preview summary with `scripts/ci/run-native-summary.py` from the
passing `native-recovery` cohort directory and the exact release files the
plan will pin:

```sh
python3 scripts/ci/run-native-summary.py "$EVIDENCE" \
  --artifact vmmd=/opt/faas/candidate/vmmd \
  --artifact kernel=/srv/fc/base/vmlinux \
  --artifact base=/srv/fc/base/runner-node24-amd64.ext4 \
  --artifact guest_executor=/opt/faas/candidate/guest-init \
  --artifact firecracker=/opt/firecracker/firecracker \
  --artifact jailer=/opt/firecracker/jailer \
  --artifact jail_helper=/opt/faas/candidate/vmmd-jail-helper \
  > /var/lib/faas/run-release/native-summary.json
```

It counts only what the cohort logged after its assertions passed (one
settlement witness per fixture, KVM-only wake witnesses, post-crash
leakchecks), checks that the logs are the bytes the functional verdict hashed,
and refuses any artifact whose SHA-256 is not in the cohort's
`artifacts.sha256`. It always writes `bare_metal_host` from the observed host
and `p0_3_complete`/`runtime_release_eligibility` as false, so the summary
passes only a preview-virtualized plan. Because the release pins must be the
tested bytes, run the cohort against the candidate release's binaries, guest
init and the node's runtime base, not a source build. Review the JSON before
`prepare`.

Release mode (ADR-171 amendment 3): copy the release's `vmmd`,
`vmmd-jail-helper`, `init`, `vmlinux`, `runner-node24-amd64.ext4` (the
signed generation the nodes use, not the plain S3 key), `firecracker` and
`jailer` into one directory as regular files, and run the cohort from the
release's source commit with `FAAS_RUN_LIFECYCLE_RELEASE_DIR=<dir>` and
`FAAS_TEST_KERNEL=<dir>/vmlinux`. The runner puts that Firecracker and jailer
first on its own `PATH` and refuses to start if they are not the binaries it
runs. The matrix then runs on the
release vmmd; the six capture-checkpoint scenarios skip there and run in a
second pass on a `metal`-tagged vmmd built from the same commit. The summary
gains a `fault_injection` section with that build's hash and its own counts.
preflight takes checkpoint scenarios only from it and everything else only
from the release section, refuses a fault-injection vmmd equal to the
candidate, and expects 22 release-binary runs (six native) plus 11
fault-injection runs with five post-crash leakchecks.

`prepare` hashes files and emits JSON. It does not approve artifacts, execute
the referenced rollback binary or attest qualification. Review the paths,
source identity, hashes and release signatures independently before using
the plan. Rebuild the plan after any input changes; do not overwrite a saved
plan/result that records an attempted release. No automatic chmod, directory
creation, state deletion or configuration repair occurs.

Use resolved, versioned files for binaries and runtime artifacts. File symlinks
are refused, including convenience links such as `/usr/local/bin/firecracker`.

## Production preflight

```sh
/opt/faas/candidate/vmmd run-release preflight \
  --plan /var/lib/faas/run-release/plan.json \
  > /var/lib/faas/run-release/preflight.json
```

Exit 0 means this local check passed. Exit 3 means hold the rollout and inspect
the JSON checks. Exit 1 means invalid input or a config/read failure; parser
diagnostics and TOML contents are not exported. An invocation error must also
hold the rollout. The command has a two-minute deadline; input JSON is bounded
to 2 MiB and inventories to 100,000 entries per root. Runtime binaries, rootfs
and kernel artifacts are streamed without the JSON size cap.

The host probe requires Linux amd64, accessible KVM API 12, cgroups v2 and an
explicit `systemd-detect-virt` result of `none`. Missing/unknown virtualization
does not pass. Inventories count directories and regular files; symlinks and
special files block. Counts do not establish valid ownership or zero leaks.

The independently reviewed native acceptance summary uses
`gregale.run-native-recovery-summary/v1`. Production preflight requires:

- `functional_pass`, `bare_metal_host`, `p0_3_complete` and
  `runtime_release_eligibility` all true, with the native owner-v3 profile.
- The exact qualified source and a nonvirtualized x86_64 KVM observation.
- `release_artifact_sha256` containing measured `vmmd`, `kernel`, `base`,
  `guest_executor`, `firecracker`, `jailer` and `jail_helper` hashes matching
  the plan. Obtain these from the native acceptance owner; adding hashes to
  an old report does not qualify a changed binary or runtime image.
- Every named scenario in the ten native recovery, nine template/clone and
  seven warm/OOM matrices, successful process/leak exits, 27 customer Runs
  reconciled exactly once, erased payloads, zero template-account Runs,
  27 KVM-only wake receipts and all within-fixture cleanup checks.

The existing internal-node report is functional-only, reports Google
virtualization and lacks production release eligibility. It intentionally
cannot pass. The current acceptance exporter never sets that eligibility;
supported-native qualification and evidence export remain the next gate.
Do not turn report fields true manually. Existing image admission and ADR-739
qualification provide independent provenance/eligibility checks at runtime.

## Compatible rollback

```sh
/opt/faas/candidate/vmmd run-release rollback \
  --plan /var/lib/faas/run-release/plan.json \
  > /var/lib/faas/run-release/rollback-check.json
```

This checks the pinned compatible target and writer-disabled configuration;
it does not install them. It retains the acceptance bytes but does not require
the failed candidate to have passed new-release qualification. Consequently a
compatible rollback can be checked on the internal KVM node while production
preflight remains blocked. Its JSON has `production_enablement_checked=false`
and `runtime_admission_granted=false`.

1. Disable schedd's `FAAS_EXECUTION_TEMPLATE_CAPTURE` through the existing
   rollout mechanism. Retain the platform account, catalog and artifact roots.
2. Use the existing node drain and operation-completion barrier. Let the
   current compatible vmmd retire work and capture flights. Inventory counts
   do not replace this barrier or authorize killing a process.
3. Re-run `rollback` under the rollout lock immediately before replacement.
   Require exit 0, then install only the pinned compatible binary/configuration
   using the normal signed installer. Keep native recovery and launch-owner
   readers enabled; keep all retained paths and audit records.
4. Run base-adoption, restart/reconnect, physical cleanup and usage checks
   before undraining. Retain cold fallback for incompatible templates.

The tool supplies no older-reader downgrade, migration, automatic rollback,
root removal or catalog GC. An empty native journal does not relax the reader
gate. Retained incomplete captures must not be deleted to make an old release
start. An incompatible target requires a compatible rollback release or a
separately designed state migration.

See the [decision](../adr/20261114020000-run-release-preflight-rollback.md),
[lifecycle acceptance](run-lifecycle-acceptance.md) and
[Run roadmap](../gregale-run-roadmap.md).
