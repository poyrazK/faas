from typing import Literal

SecretRotationPolicyKind = Literal["app", "default", "group", "project_environment"]

SECRET_ROTATION_POLICY_KIND_VALUES: set[SecretRotationPolicyKind] = {
    "app",
    "default",
    "group",
    "project_environment",
}


def check_secret_rotation_policy_kind(value: str) -> SecretRotationPolicyKind:
    if value in SECRET_ROTATION_POLICY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_ROTATION_POLICY_KIND_VALUES!r}")
