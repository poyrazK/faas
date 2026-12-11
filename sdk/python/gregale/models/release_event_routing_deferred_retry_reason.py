from typing import Literal

ReleaseEventRoutingDeferredRetryReason = Literal[
    "attempt_changed", "authorization_changed", "receipt_expired", "route_changed"
]

RELEASE_EVENT_ROUTING_DEFERRED_RETRY_REASON_VALUES: set[ReleaseEventRoutingDeferredRetryReason] = {
    "attempt_changed",
    "authorization_changed",
    "receipt_expired",
    "route_changed",
}


def check_release_event_routing_deferred_retry_reason(value: str) -> ReleaseEventRoutingDeferredRetryReason:
    if value in RELEASE_EVENT_ROUTING_DEFERRED_RETRY_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_DEFERRED_RETRY_REASON_VALUES!r}"
    )
