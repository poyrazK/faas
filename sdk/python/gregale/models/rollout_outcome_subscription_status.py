from typing import Literal

RolloutOutcomeSubscriptionStatus = Literal["already_subscribed", "subscribed"]

ROLLOUT_OUTCOME_SUBSCRIPTION_STATUS_VALUES: set[RolloutOutcomeSubscriptionStatus] = {
    "already_subscribed",
    "subscribed",
}


def check_rollout_outcome_subscription_status(value: str) -> RolloutOutcomeSubscriptionStatus:
    if value in ROLLOUT_OUTCOME_SUBSCRIPTION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROLLOUT_OUTCOME_SUBSCRIPTION_STATUS_VALUES!r}")
