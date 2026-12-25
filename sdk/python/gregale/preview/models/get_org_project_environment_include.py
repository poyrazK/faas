from typing import Literal

GetOrgProjectEnvironmentInclude = Literal["deletion"]

GET_ORG_PROJECT_ENVIRONMENT_INCLUDE_VALUES: set[GetOrgProjectEnvironmentInclude] = {
    "deletion",
}


def check_get_org_project_environment_include(value: str) -> GetOrgProjectEnvironmentInclude:
    if value in GET_ORG_PROJECT_ENVIRONMENT_INCLUDE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_ORG_PROJECT_ENVIRONMENT_INCLUDE_VALUES!r}")
