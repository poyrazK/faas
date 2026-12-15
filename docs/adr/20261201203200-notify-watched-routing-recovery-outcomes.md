# Notify publisher webhooks of saved watched receipt recovery outcomes

Saving the first terminal handler result creates a pending notice for an
approved backfill item that matches an eligible watch. The match uses the
routing incident, original outbox ID, event identity, and acceptance time.
The database records the result and pending notice in one transaction.

The worker resumes from pending notices after startup. It checks the
publisher and subscriber scope, resolves the publisher’s enabled webhook
subscriptions, and commits the outbox entry and removal of the pending
notice together. The backfill job ID and original outbox ID determine the
outbox source ID. The notice includes the saved outcome and existing item
and review links.
