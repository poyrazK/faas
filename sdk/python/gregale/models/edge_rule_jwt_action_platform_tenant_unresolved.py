from typing import Literal

EdgeRuleJWTActionPlatformTenantUnresolved = Literal["pass", "reject"]

EDGE_RULE_JWT_ACTION_PLATFORM_TENANT_UNRESOLVED_VALUES: set[EdgeRuleJWTActionPlatformTenantUnresolved] = {
    "pass",
    "reject",
}


def check_edge_rule_jwt_action_platform_tenant_unresolved(value: str) -> EdgeRuleJWTActionPlatformTenantUnresolved:
    if value in EDGE_RULE_JWT_ACTION_PLATFORM_TENANT_UNRESOLVED_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {EDGE_RULE_JWT_ACTION_PLATFORM_TENANT_UNRESOLVED_VALUES!r}"
    )
