from typing import Literal

DeploymentConfigurationStatusPostgresChanges = Literal["pending", "pending_install"]

DEPLOYMENT_CONFIGURATION_STATUS_POSTGRES_CHANGES_VALUES: set[DeploymentConfigurationStatusPostgresChanges] = {
    "pending",
    "pending_install",
}


def check_deployment_configuration_status_postgres_changes(value: str) -> DeploymentConfigurationStatusPostgresChanges:
    if value in DEPLOYMENT_CONFIGURATION_STATUS_POSTGRES_CHANGES_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_CONFIGURATION_STATUS_POSTGRES_CHANGES_VALUES!r}"
    )
