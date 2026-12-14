from typing import Literal

EmailStandingState = Literal["held", "ok", "paused", "suspended", "warned"]

EMAIL_STANDING_STATE_VALUES: set[EmailStandingState] = {
    "held",
    "ok",
    "paused",
    "suspended",
    "warned",
}


def check_email_standing_state(value: str) -> EmailStandingState:
    if value in EMAIL_STANDING_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EMAIL_STANDING_STATE_VALUES!r}")
