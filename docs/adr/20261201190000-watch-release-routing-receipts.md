# Watch unresolved release routing receipts

When a restored routing incident has unresolved receipt evidence, a publisher
operator can ask Gregale to check a selected receipt in the background. The
request identifies the incident, event source and ID, and exact platform
acceptance time. Gregale stores the original outbox ID and returns the same
watch on retry. Each account can keep 100 active watches.

APID samples due watches on startup and at the release watch cadence. A worker
locks each due watch and reads the existing incident receipt evidence in one
transaction. It records verified original delivery, newly eligible recovery,
receipt expiration, or unavailable evidence. Pending and incomplete evidence
stays under observation until a terminal outcome. The release timeline derives
the start and finish from the stored watch.

The same transaction enqueues `deployment.event_routing_receipt_updated` for
matching publisher app webhooks, using the watch ID as the outbox source ID.
Recovery still requires current eligibility evidence and a separately approved
selection.
