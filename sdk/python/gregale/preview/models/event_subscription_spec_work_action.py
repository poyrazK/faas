from typing import Literal

EventSubscriptionSpecWorkAction = Literal["cancel_pending", "invoke"]

EVENT_SUBSCRIPTION_SPEC_WORK_ACTION_VALUES: set[EventSubscriptionSpecWorkAction] = {
    "cancel_pending",
    "invoke",
}


def check_event_subscription_spec_work_action(value: str) -> EventSubscriptionSpecWorkAction:
    if value in EVENT_SUBSCRIPTION_SPEC_WORK_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EVENT_SUBSCRIPTION_SPEC_WORK_ACTION_VALUES!r}")
