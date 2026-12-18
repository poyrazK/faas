from typing import Literal

FunnelAlertHistoryEntryTransition = Literal["fired", "recovered"]

FUNNEL_ALERT_HISTORY_ENTRY_TRANSITION_VALUES: set[FunnelAlertHistoryEntryTransition] = {
    "fired",
    "recovered",
}


def check_funnel_alert_history_entry_transition(value: str) -> FunnelAlertHistoryEntryTransition:
    if value in FUNNEL_ALERT_HISTORY_ENTRY_TRANSITION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FUNNEL_ALERT_HISTORY_ENTRY_TRANSITION_VALUES!r}")
