# Locating delays in DNS and first byte

Keep caller location, workload, response, park status and connection reuse
constant when comparing builds. Collect the client DNS, TCP, TLS and first-byte
times alongside the gateway wake ID. A reused connection can skip all three
setup steps. A lookup from outside Gregale will use the caller's resolver.

## Guest DNS

On the normal guest DNS listener, `gateway_guest_dns_duration_seconds` covers
external questions that reach the forwarder. Local answers and names refused
before forwarding are excluded. Query type is the first question's `a`, `aaaa`
or `other`. The histogram has no hostname, tenant or IP labels.

| Phase | Sample boundary |
| --- | --- |
| `capture` | Capture the network owner before resolution, when configured. |
| `upstream` | One resolver started within the shared deadline, including any TCP fallback. |
| `grant` | Register returned addresses for the captured owner, when called. Includes any database endpoint refresh. |
| `forward` | One full call through the response write attempt, including retries and hooks. |

Check the sample count before interpreting a percentile. Compare the same
nodes and traffic window. The full call includes its phases, so keep those
percentiles separate.

```promql
histogram_quantile(0.95,
  sum by (instance, qtype, phase, outcome, le) (
    rate(gateway_guest_dns_duration_seconds_bucket[15m])
  )
)
```

Average resolver attempts per forwarded question shows where the gateway is
trying additional resolvers. A request that exhausts its budget during owner
capture has zero attempts. A skipped backup contributes no sample. Compare
active windows with enough completed calls.

```promql
sum by (instance, qtype) (rate(gateway_guest_dns_duration_seconds_count{phase="upstream"}[15m]))
/
sum by (instance, qtype) (rate(gateway_guest_dns_duration_seconds_count{phase="forward"}[15m]))
```

For A and AAAA, `nodata` means a successful response lacked a record of the
requested type, even if it contained a CNAME. `nxdomain` means the resolver
reported a missing name. A positive AAAA reply suppressed by guest IPv6
policy has upstream outcome `answer` and forward outcome `filtered`.
`blocked` indicates a denied answer. The forward outcome is `truncated` if the
gateway wrote a partial UDP response requiring a guest TCP retry. A failed
response write takes precedence as `write_error`, even for a blocked answer or
SERVFAIL. Both outcomes preserve the original upstream sample. A successful
write only confirms acceptance by the local writer.

Check `capture` and `grant` errors
independently because a guest can receive a DNS reply even when a hook fails.

If upstream dominates, inspect the configured resolver and repeat A and AAAA
probes across TTL boundaries before changing caching. If a local phase dominates,
check the corresponding VM service RPC and database index refresh duration.

## Wake selection

Compare `pre_wake_environment_ms` on correlated `wake.boot_started` events for
coordinated wakes. Direct admission resolves deployment policy in
`pre_rpc_reads_ms`. Keep owner-cache hits, thaws, restores and cold boots in
separate cohorts. Track database pool waits, admission failures, and gateway
time to first upstream byte alongside these spans. Run the existing
[restore performance gate](snapshot-restore-performance.md) for release evidence.

For a repeatable local comparison, run the same benchmark on each revision with
the test fixture present. Each simulated read waits 3 ms. This isolates scheduling
overlap and cannot predict customer latency.

```sh
go test ./pkg/sched -run '^$' -bench '^BenchmarkWakePolicySelection$' -benchmem -benchtime=80x -count=5
```

## Explicitly parked apps

Compare `schedd_wake_rpc_duration_seconds` by phase for requests that
reactivate an explicitly parked app. Match exemplars by wake ID. Keep
natural idle restores separate because they can skip the lifecycle change.

- `pre_wake_transition` includes the claim and the handoff to the wake path.
  The scheduler locks the app before sending the three claim writes in a
  single PostgreSQL batch. This phase includes more than the writes.
- `post_wake_verify` covers the app and resource account rechecks after
  the wake returns, including assembly of the coordinator result. PostgreSQL
  reads the current app and resource owner in one statement. Personal and
  shared apps can follow different ownership rules. Compare each group on
  its own and check that a park or hold during boot still prevents routing.
- `post_wake_complete` covers the completion attempt through any immediate
  webhook relay and audit, before the leader releases its followers.

Only leaders that claimed the park and return a usable result record the
two post-wake phases. A completion error can still leave a pending event
for recovery. Check transition errors and pending events alongside latency.
Compare requests with and without matching webhooks separately. Use the
change in histogram sum divided by the change in count for sub-10 ms means.
The first bucket ends at 10 ms. Measure client time to first byte directly.

## Startup CPU reservation

For a boosted wake, the scheduler reserves the peak CPU quota before boot.
The update that marks the instance running also records the shorter deadline
based on the VM response. If publication rolls back, the provisional deadline
remains in place until cleanup or retry.

Compare boosted cold boots and restores separately. For each wake, add
`post_rpc_pre_commit_ms` and `post_rpc_publish_ms` before calculating percentiles.
Check the full RPC-to-running interval and client first-byte time too. Use wakes
without a boost as a control. Keep the database location and connection reuse
constant across builds.

## Restored guest handshake

Match the successful `resume hook timing` record to the restore by instance
and time. Compare one-attempt handshakes separately from retries. An outer
transport retry starts a fresh `attempts` count.

| Field | What it measures |
| --- | --- |
| `connect_ms` | All dial and CONNECT attempts for this call, including retry waits. |
| `connect_wait_us` | Time from writing the successful CONNECT to parsing its reply. Already included in `connect_ms`. |
| `write_ms` | Preparing and sending the resume request. |
| `ack_ms` | Time from sending the request to reading the guest acknowledgement. |
| `post_ack_us` | Reading capabilities and optional timings, completing validation and recording any receipt. |

If `ack_ms` dominates and the guest reports timings, compare `guest_total_us`
with `guest_outside_us` on the same wake. The latter estimates the wait outside
the guest handler, including transport and scheduling. If the handler dominates,
check its individual stages, including `guest_userspace_reseed_us`. A missing
timing frame leaves these values unknown.

This benchmark isolates the two replies on a connected Unix socket. It includes
the peer writes and decoding. Measure VM resume and client first byte separately.

```sh
go test ./pkg/fcvm -run '^$' -bench '^BenchmarkResumeReplyReads$' -benchmem -benchtime=3000x -count=5
```
