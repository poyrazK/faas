from typing import Literal

ReleaseEventRoutingRetryBatchItemReason = Literal[
    "attempt_changed", "authorization_changed", "receipt_expired", "route_changed"
]

RELEASE_EVENT_ROUTING_RETRY_BATCH_ITEM_REASON_VALUES: set[ReleaseEventRoutingRetryBatchItemReason] = {
    "attempt_changed",
    "authorization_changed",
    "receipt_expired",
    "route_changed",
}


def check_release_event_routing_retry_batch_item_reason(value: str) -> ReleaseEventRoutingRetryBatchItemReason:
    if value in RELEASE_EVENT_ROUTING_RETRY_BATCH_ITEM_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RETRY_BATCH_ITEM_REASON_VALUES!r}"
    )
