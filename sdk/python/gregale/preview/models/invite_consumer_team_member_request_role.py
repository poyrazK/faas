from typing import Literal

InviteConsumerTeamMemberRequestRole = Literal["admin", "member"]

INVITE_CONSUMER_TEAM_MEMBER_REQUEST_ROLE_VALUES: set[InviteConsumerTeamMemberRequestRole] = {
    "admin",
    "member",
}


def check_invite_consumer_team_member_request_role(value: str) -> InviteConsumerTeamMemberRequestRole:
    if value in INVITE_CONSUMER_TEAM_MEMBER_REQUEST_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INVITE_CONSUMER_TEAM_MEMBER_REQUEST_ROLE_VALUES!r}")
