# Run code before a snapshot of your app

Gregale takes a snapshot of your app's memory after it becomes ready on deploy, and every
wake restores that snapshot. If your app holds state that must not be copied
into every restore, such as buffered writes, open leases or locks, release it
first with a `before_checkpoint` hook.

## Declare the hook

```yaml
lifecycle:
  before_checkpoint:
    path: /internal/before-checkpoint
    timeout_ms: 500
  after_restore:
    path: /internal/after-restore
    timeout_ms: 500
```

Gregale sends one `POST`, with no body and the header
`X-Faas-Before-Checkpoint: 1`, to the app's loopback listener before pausing
it for the snapshot. Return a 2xx status to allow the capture.

- The timeout defaults to 500 ms and can be at most 2 seconds. The path must
  start with `/`.
- Accept the call only from a loopback address with that header.
- Make it idempotent: a failed capture may be retried.
- It applies to request and service apps.

If the hook closes connections or clears state, reopen or rebuild them in
[`after_restore`](scale-to-zero-reconnect-after-wake.md) before the restored
instance serves traffic. The Go, Node and Python SDKs serve both hooks and
their pool helpers close idle connections on both.

## When it runs

The hook runs only when Gregale captures a new snapshot, not when it reuses an
existing one. Turning it on also turns off [warm snapshots](scale-to-zero-faster-wakes.md#snapshot-a-warmed-up-instance-pro-and-scale),
because that capture resumes the same instance afterwards.

## When it fails

- On the first capture after a deploy, the deployment fails with
  `before_checkpoint_failed`.
- On a later capture, no new snapshot is published and the instance stops.

To see why:

```bash
gregale app wake-timeline my-api WAKE_ID   # shows wake.park_failed and its reason
gregale logs my-api                        # the hook's HTTP status or timeout
```

Other capture failures show as `snapshot_failed` in the wake timeline.

## Related

- [Reconnect after a wake](scale-to-zero-reconnect-after-wake.md)
- [How scaling to zero works](cold-wake.md#prepare-application-state-before-a-snapshot)
