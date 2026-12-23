# Run extensions evidence — 2026-12-23

**Result: all three VM cohorts passed on the AWS nested-KVM test host.** This
is functional evidence for the preview switches in ADR-171 amendment 11. It is
not production evidence: `bare_metal_host` is `false`.

`scripts/ci/run-run-lifecycle-acceptance.sh`, source mode, Firecracker 1.17.0.
Every cohort had 0 leaks before and after.

| Cohort | Source | Guest kernel | Result |
| --- | --- | --- | --- |
| `files-contracts` | `222100511b` | 6.1.155 | 8/8 |
| `python-data` | `c2778111cc` | 6.18.69 | 4/4 |
| `extended-environments` | `c2778111cc` | 6.18.69 | 9/9 |

`python-data` ran the published `execution-python-data-v1` image
(`sha256:fafb5a7b…cf697`) with this source's guest init.

## NumPy and pandas timing (ADR-383)

| Run | Memory | Wall time | CPU time | Peak memory |
| --- | --- | --- | --- | --- |
| Cold boot, no limits set | 128 MB | 5.4 s | 2.2 s | 75 MB |
| Template restore, first | 512 MB | 2.7 s | 1.8 s | 85 MB |
| Template restore, second | 512 MB | 1.9 s | 1.7 s | 85 MB |

The old 5 s default would have ended the cold boot, so the profile now has its
own defaults. Bare-metal times are not measured yet.

## Dependency environment sizes

The final size counts the base image plus the packages, against 256 MiB on
Hobby, 512 MiB on Pro and 1024 MiB on Scale.

| Environment | Size | Build test |
| --- | --- | --- |
| Node 24, `is-number` | 406 MiB | 235 s |
| Python 3.13, `six` | 238 MiB | 78 s |

**Open:** on the Debian slim installer images these tests use, no Node
environment fits Hobby, and Python leaves about 18 MiB for packages. Choose
smaller installer images or change the allowance before turning environments on.

## Attempts that did not count

`extended-environments` failed three times on the test setup: twice the host
had less than the 20 GiB a build drive needs, and once the 6.1.155 test kernel
had no FUSE, which the builder VM needs.

Raw evidence is on the test host in `~/runext-272427b9-*-evidence`.
