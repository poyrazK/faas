from typing import Literal

ReleaseEventRoutingRetryBatchItemState = Literal["pending", "queued", "stopped", "waiting"]

RELEASE_EVENT_ROUTING_RETRY_BATCH_ITEM_STATE_VALUES: set[ReleaseEventRoutingRetryBatchItemState] = {
    "pending",
    "queued",
    "stopped",
    "waiting",
}


def check_release_event_routing_retry_batch_item_state(value: str) -> ReleaseEventRoutingRetryBatchItemState:
    if value in RELEASE_EVENT_ROUTING_RETRY_BATCH_ITEM_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RETRY_BATCH_ITEM_STATE_VALUES!r}"
    )
