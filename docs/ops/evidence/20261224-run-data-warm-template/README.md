# Data templates restored with NumPy and pandas loaded — 2026-12-24

**Result: passed on the AWS nested-KVM test host.** Functional evidence for
ADR-171 amendment 12. It is not production evidence: the host is virtualized.

`scripts/ci/run-run-lifecycle-acceptance.sh`, cohort `python-data`, source mode,
Firecracker 1.17.0, guest kernel 6.18.69, the published
`execution-python-data-v1` image (`sha256:fafb5a7b…cf697`) with each source's
guest init. Every cohort had 0 leaks before and after.

| Source | What it has | Host | Cold boot | Template restores: wall | CPU |
| --- | --- | --- | --- | --- | --- |
| `c2778111cc` (2026-12-23) | Import inside the Run | shared | 5.4 s | 2.7 s, 1.9 s | 1.8 s, 1.7 s |
| `7dd1d79c2c` | Import before the template | shared, busy | 5.9 s | 1.21–1.27 s | 1.16–1.20 s |
| `98cb15b978` | The same, with counters | quiet | 2.0 s | 0.80–0.82 s | 0.79–0.80 s |
| `b914c00bd3` | And no teardown at exit | quiet | 2.0 s | 0.21–0.22 s | 0.20–0.21 s |
| `2acfd72613` | And the Run's own objects finalized | shared, busy | 4.0 s | 0.32–0.36 s | 0.28–0.29 s |

Compare the third and fourth rows for the teardown: same host, same load. The
host was busier in the other rows, so read those only as a direction. The last
row is the code that ships: it writes out the files a Run left open and
finalizes its objects before it leaves. Its cold boot also took twice as long
as on the quiet host, so what that step costs was not separated from the load. The import
before the template was not measured against the old code on a quiet host.

`7dd1d79c2c` failed the test's 1,000 ms CPU limit. The limit is now 600 ms.

In each cohort three Runs restored from one template drew different values from
`random`, NumPy's global generator, `numpy.random.default_rng` and `tempfile`.

**Open:** bare-metal times. Page reads from a template cost more under nested
virtualization, so the gain there may be smaller.

Raw evidence is on the test host in `~/runext-272427b9-python-data-warm*-evidence`.
