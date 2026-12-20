from typing import Literal

ListEmailMessagesStatus = Literal[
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

LIST_EMAIL_MESSAGES_STATUS_VALUES: set[ListEmailMessagesStatus] = {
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


def check_list_email_messages_status(value: str) -> ListEmailMessagesStatus:
    if value in LIST_EMAIL_MESSAGES_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_EMAIL_MESSAGES_STATUS_VALUES!r}")
