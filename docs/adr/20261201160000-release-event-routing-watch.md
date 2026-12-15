# Watch for event routing drift after cutover

A release that passed a one-hop rehearsal is eligible for routing monitoring while it serves all production traffic. Each serving window tracks the last evaluated routing revision for its resource namespace. A committed revision change wakes the watcher. A bounded periodic scan catches up after reconnects and restarts.

The watcher evaluates the saved fixture envelopes with the same production matcher used for the promotion gate. The evaluation uses the actual enabled subscriptions, including the publisher's. The watch observes one consistent database snapshot and commits its revision checkpoint, incident changes and webhook outbox entries together.

The first confirmed routing change opens one incident for the window. Subsequent checks keep that incident open until the tested route is restored. A later drift can start a new incident. Replacing the release ends monitoring for its previous window and retains its incident history. Incident transitions require sufficient rehearsal evidence.

The release timeline records detection and restoration. Configure either or both of the app webhook events `deployment.event_routing_drift_detected` and `deployment.event_routing_restored` to receive the incident ID, reason, fixture and visible subscription identity. The incident includes recipient identifiers for apps in the publisher’s organization. The watcher reads saved evidence, records incidents and queues webhook notifications.
