from typing import Literal

RolloutOutcomeSubscriptionEvent = Literal["rollout.outcome.recorded"]

ROLLOUT_OUTCOME_SUBSCRIPTION_EVENT_VALUES: set[RolloutOutcomeSubscriptionEvent] = {
    "rollout.outcome.recorded",
}


def check_rollout_outcome_subscription_event(value: str) -> RolloutOutcomeSubscriptionEvent:
    if value in ROLLOUT_OUTCOME_SUBSCRIPTION_EVENT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROLLOUT_OUTCOME_SUBSCRIPTION_EVENT_VALUES!r}")
