from typing import Literal

ConsumerTeamUsageMemberRole = Literal["admin", "member", "owner"]

CONSUMER_TEAM_USAGE_MEMBER_ROLE_VALUES: set[ConsumerTeamUsageMemberRole] = {
    "admin",
    "member",
    "owner",
}


def check_consumer_team_usage_member_role(value: str) -> ConsumerTeamUsageMemberRole:
    if value in CONSUMER_TEAM_USAGE_MEMBER_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CONSUMER_TEAM_USAGE_MEMBER_ROLE_VALUES!r}")
