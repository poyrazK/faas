from typing import Literal

ReleaseEventRoutingDeferredRetryState = Literal["queued", "stopped", "waiting"]

RELEASE_EVENT_ROUTING_DEFERRED_RETRY_STATE_VALUES: set[ReleaseEventRoutingDeferredRetryState] = {
    "queued",
    "stopped",
    "waiting",
}


def check_release_event_routing_deferred_retry_state(value: str) -> ReleaseEventRoutingDeferredRetryState:
    if value in RELEASE_EVENT_ROUTING_DEFERRED_RETRY_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_DEFERRED_RETRY_STATE_VALUES!r}"
    )
