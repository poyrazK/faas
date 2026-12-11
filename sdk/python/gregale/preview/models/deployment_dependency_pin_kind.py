from typing import Literal

DeploymentDependencyPinKind = Literal["image"]

DEPLOYMENT_DEPENDENCY_PIN_KIND_VALUES: set[DeploymentDependencyPinKind] = {
    "image",
}


def check_deployment_dependency_pin_kind(value: str) -> DeploymentDependencyPinKind:
    if value in DEPLOYMENT_DEPENDENCY_PIN_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_DEPENDENCY_PIN_KIND_VALUES!r}")
