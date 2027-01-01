from typing import Literal

GetProjectEnvironmentInclude = Literal["deletion"]

GET_PROJECT_ENVIRONMENT_INCLUDE_VALUES: set[GetProjectEnvironmentInclude] = {
    "deletion",
}


def check_get_project_environment_include(value: str) -> GetProjectEnvironmentInclude:
    if value in GET_PROJECT_ENVIRONMENT_INCLUDE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_PROJECT_ENVIRONMENT_INCLUDE_VALUES!r}")
