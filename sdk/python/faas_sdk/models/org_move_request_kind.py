from typing import Literal

OrgMoveRequestKind = Literal["app", "project"]

ORG_MOVE_REQUEST_KIND_VALUES: set[OrgMoveRequestKind] = {
    "app",
    "project",
}


def check_org_move_request_kind(value: str) -> OrgMoveRequestKind:
    if value in ORG_MOVE_REQUEST_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ORG_MOVE_REQUEST_KIND_VALUES!r}")
