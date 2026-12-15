from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionItemLastAttemptTrigger = Literal[
    "account_plan_upgrade", "consumer_limit_increase", "scheduled_check", "slot_release"
]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_LAST_ATTEMPT_TRIGGER_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionItemLastAttemptTrigger
] = {
    "account_plan_upgrade",
    "consumer_limit_increase",
    "scheduled_check",
    "slot_release",
}


def check_release_event_routing_handler_retry_selection_item_last_attempt_trigger(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionItemLastAttemptTrigger:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_LAST_ATTEMPT_TRIGGER_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_LAST_ATTEMPT_TRIGGER_VALUES!r}"
    )
