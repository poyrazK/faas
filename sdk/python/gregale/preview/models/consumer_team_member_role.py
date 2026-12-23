from typing import Literal

ConsumerTeamMemberRole = Literal["admin", "member", "owner"]

CONSUMER_TEAM_MEMBER_ROLE_VALUES: set[ConsumerTeamMemberRole] = {
    "admin",
    "member",
    "owner",
}


def check_consumer_team_member_role(value: str) -> ConsumerTeamMemberRole:
    if value in CONSUMER_TEAM_MEMBER_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CONSUMER_TEAM_MEMBER_ROLE_VALUES!r}")
