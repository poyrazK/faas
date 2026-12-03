from typing import Literal

ProjectReleaseImpactPostgresSwitchScope = Literal["migration", "runtime"]

PROJECT_RELEASE_IMPACT_POSTGRES_SWITCH_SCOPE_VALUES: set[
    ProjectReleaseImpactPostgresSwitchScope
] = {
    "migration",
    "runtime",
}


def check_project_release_impact_postgres_switch_scope(
    value: str,
) -> ProjectReleaseImpactPostgresSwitchScope:
    if value in PROJECT_RELEASE_IMPACT_POSTGRES_SWITCH_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_IMPACT_POSTGRES_SWITCH_SCOPE_VALUES!r}"
    )
