from typing import Literal

OrgMoveResponseKind = Literal["app", "project"]

ORG_MOVE_RESPONSE_KIND_VALUES: set[OrgMoveResponseKind] = {
    "app",
    "project",
}


def check_org_move_response_kind(value: str) -> OrgMoveResponseKind:
    if value in ORG_MOVE_RESPONSE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ORG_MOVE_RESPONSE_KIND_VALUES!r}")
