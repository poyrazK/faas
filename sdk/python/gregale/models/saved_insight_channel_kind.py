from typing import Literal

SavedInsightChannelKind = Literal["email", "pagerduty", "slack"]

SAVED_INSIGHT_CHANNEL_KIND_VALUES: set[SavedInsightChannelKind] = {
    "email",
    "pagerduty",
    "slack",
}


def check_saved_insight_channel_kind(value: str) -> SavedInsightChannelKind:
    if value in SAVED_INSIGHT_CHANNEL_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SAVED_INSIGHT_CHANNEL_KIND_VALUES!r}")
