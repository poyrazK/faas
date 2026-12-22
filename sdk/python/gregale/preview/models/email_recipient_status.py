from typing import Literal

EmailRecipientStatus = Literal[
    "accepted",
    "bounced",
    "cancelled",
    "claimed",
    "complained",
    "deferred",
    "expired",
    "failed",
    "queued",
    "submitted",
    "submitting",
    "suppressed",
    "uncertain",
]

EMAIL_RECIPIENT_STATUS_VALUES: set[EmailRecipientStatus] = {
    "accepted",
    "bounced",
    "cancelled",
    "claimed",
    "complained",
    "deferred",
    "expired",
    "failed",
    "queued",
    "submitted",
    "submitting",
    "suppressed",
    "uncertain",
}


def check_email_recipient_status(value: str) -> EmailRecipientStatus:
    if value in EMAIL_RECIPIENT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EMAIL_RECIPIENT_STATUS_VALUES!r}")
