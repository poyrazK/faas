from typing import Literal

ReleaseDiffRouteRuleValidationMode = Literal["block", "observe", "warn"]

RELEASE_DIFF_ROUTE_RULE_VALIDATION_MODE_VALUES: set[ReleaseDiffRouteRuleValidationMode] = {
    "block",
    "observe",
    "warn",
}


def check_release_diff_route_rule_validation_mode(value: str) -> ReleaseDiffRouteRuleValidationMode:
    if value in RELEASE_DIFF_ROUTE_RULE_VALIDATION_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_ROUTE_RULE_VALIDATION_MODE_VALUES!r}")
