from typing import Literal

AppHealthNextActionKind = Literal["deployment_build_logs", "request_evidence"]

APP_HEALTH_NEXT_ACTION_KIND_VALUES: set[AppHealthNextActionKind] = {
    "deployment_build_logs",
    "request_evidence",
}


def check_app_health_next_action_kind(value: str) -> AppHealthNextActionKind:
    if value in APP_HEALTH_NEXT_ACTION_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_HEALTH_NEXT_ACTION_KIND_VALUES!r}")
