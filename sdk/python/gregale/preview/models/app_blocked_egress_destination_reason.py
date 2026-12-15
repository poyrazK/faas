from typing import Literal

AppBlockedEgressDestinationReason = Literal[
    "forbidden_port",
    "internal_address",
    "mail_port",
    "metadata_address",
    "non_tcp",
    "other",
    "outside_allowlist",
    "port_not_open",
    "unresolved_address",
]

APP_BLOCKED_EGRESS_DESTINATION_REASON_VALUES: set[AppBlockedEgressDestinationReason] = {
    "forbidden_port",
    "internal_address",
    "mail_port",
    "metadata_address",
    "non_tcp",
    "other",
    "outside_allowlist",
    "port_not_open",
    "unresolved_address",
}


def check_app_blocked_egress_destination_reason(value: str) -> AppBlockedEgressDestinationReason:
    if value in APP_BLOCKED_EGRESS_DESTINATION_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_BLOCKED_EGRESS_DESTINATION_REASON_VALUES!r}")
