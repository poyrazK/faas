from typing import Literal

EventLossGateStatus = Literal["failed", "inconclusive", "passed"]

EVENT_LOSS_GATE_STATUS_VALUES: set[EventLossGateStatus] = {
    "failed",
    "inconclusive",
    "passed",
}


def check_event_loss_gate_status(value: str) -> EventLossGateStatus:
    if value in EVENT_LOSS_GATE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EVENT_LOSS_GATE_STATUS_VALUES!r}")
