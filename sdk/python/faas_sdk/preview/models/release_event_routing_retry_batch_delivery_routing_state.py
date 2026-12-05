from typing import Literal

ReleaseEventRoutingRetryBatchDeliveryRoutingState = Literal[
    "cancelled", "enqueued", "failed", "filtered", "pending", "processing"
]

RELEASE_EVENT_ROUTING_RETRY_BATCH_DELIVERY_ROUTING_STATE_VALUES: set[
    ReleaseEventRoutingRetryBatchDeliveryRoutingState
] = {
    "cancelled",
    "enqueued",
    "failed",
    "filtered",
    "pending",
    "processing",
}


def check_release_event_routing_retry_batch_delivery_routing_state(
    value: str,
) -> ReleaseEventRoutingRetryBatchDeliveryRoutingState:
    if value in RELEASE_EVENT_ROUTING_RETRY_BATCH_DELIVERY_ROUTING_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RETRY_BATCH_DELIVERY_ROUTING_STATE_VALUES!r}"
    )
