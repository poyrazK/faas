from typing import Literal

ConsumerTeamMemberStatus = Literal["active", "invited", "removed"]

CONSUMER_TEAM_MEMBER_STATUS_VALUES: set[ConsumerTeamMemberStatus] = {
    "active",
    "invited",
    "removed",
}


def check_consumer_team_member_status(value: str) -> ConsumerTeamMemberStatus:
    if value in CONSUMER_TEAM_MEMBER_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CONSUMER_TEAM_MEMBER_STATUS_VALUES!r}")
