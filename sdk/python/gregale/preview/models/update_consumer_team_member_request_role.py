from typing import Literal

UpdateConsumerTeamMemberRequestRole = Literal["admin", "member"]

UPDATE_CONSUMER_TEAM_MEMBER_REQUEST_ROLE_VALUES: set[UpdateConsumerTeamMemberRequestRole] = {
    "admin",
    "member",
}


def check_update_consumer_team_member_request_role(value: str) -> UpdateConsumerTeamMemberRequestRole:
    if value in UPDATE_CONSUMER_TEAM_MEMBER_REQUEST_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {UPDATE_CONSUMER_TEAM_MEMBER_REQUEST_ROLE_VALUES!r}")
