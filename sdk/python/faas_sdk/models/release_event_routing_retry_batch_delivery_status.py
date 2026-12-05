from typing import Literal

ReleaseEventRoutingRetryBatchDeliveryStatus = Literal[
    "handler_pending", "handler_terminal", "routing_pending", "routing_terminal", "unknown"
]

RELEASE_EVENT_ROUTING_RETRY_BATCH_DELIVERY_STATUS_VALUES: set[ReleaseEventRoutingRetryBatchDeliveryStatus] = {
    "handler_pending",
    "handler_terminal",
    "routing_pending",
    "routing_terminal",
    "unknown",
}


def check_release_event_routing_retry_batch_delivery_status(value: str) -> ReleaseEventRoutingRetryBatchDeliveryStatus:
    if value in RELEASE_EVENT_ROUTING_RETRY_BATCH_DELIVERY_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RETRY_BATCH_DELIVERY_STATUS_VALUES!r}"
    )
