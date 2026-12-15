# Notify terminal routing outcomes for watched receipt recoveries

The item’s first terminal routing or handler result is stored with the watch
and the exact approved backfill item. Permanent failures, filtered deliveries,
and ended backfills can close routing. A failed item with a retry path remains
eligible to reach its handler. An ended job also closes the retry path for its
already failed, retryable items.

The worker claims pending outcomes and commits the webhook outbox entry and
the processed timestamp together. The processed outcome stays with its
backfill item to deduplicate across routing and handler stages, including
after the webhook outbox entry is pruned. Pending handler notices from the
previous queue can still be sent during rollout. The webhook payload adds the
stage and the routing reason while keeping the same item and review links.
