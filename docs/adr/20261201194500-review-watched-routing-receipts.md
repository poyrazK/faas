# Review a watched routing receipt before approving recovery

An eligible receipt watch adds a dashboard-relative `review_url` to its
timeline entry and publisher webhook payload. The link contains the deployment,
incident, and watch identifiers. A signed-in viewer opens it to read current
evidence for the receipt.

The review route requires read access to the publisher and tested subscriber.
It reads the stored original receipt ID and acceptance time in the same
database snapshot as the evidence. If the receipt still qualifies, the route
returns a selection for that one receipt. The existing recovery endpoint
requires deploy access and checks the evidence again before creating a backfill.

Release event impact and recovery reads use the organization’s app read
permission. Recovery approvals use the deploy permission, consistent with
other release operations.
