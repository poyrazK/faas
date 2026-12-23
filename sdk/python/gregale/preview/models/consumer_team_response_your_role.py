from typing import Literal

ConsumerTeamResponseYourRole = Literal["admin", "member", "owner"]

CONSUMER_TEAM_RESPONSE_YOUR_ROLE_VALUES: set[ConsumerTeamResponseYourRole] = {
    "admin",
    "member",
    "owner",
}


def check_consumer_team_response_your_role(value: str) -> ConsumerTeamResponseYourRole:
    if value in CONSUMER_TEAM_RESPONSE_YOUR_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CONSUMER_TEAM_RESPONSE_YOUR_ROLE_VALUES!r}")
