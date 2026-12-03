from typing import Literal

ProjectReleaseGatewayEditOperation = Literal["created", "deleted", "updated"]

PROJECT_RELEASE_GATEWAY_EDIT_OPERATION_VALUES: set[
    ProjectReleaseGatewayEditOperation
] = {
    "created",
    "deleted",
    "updated",
}


def check_project_release_gateway_edit_operation(
    value: str,
) -> ProjectReleaseGatewayEditOperation:
    if value in PROJECT_RELEASE_GATEWAY_EDIT_OPERATION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_GATEWAY_EDIT_OPERATION_VALUES!r}"
    )
