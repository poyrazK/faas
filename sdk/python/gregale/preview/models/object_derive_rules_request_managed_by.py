from typing import Literal

ObjectDeriveRulesRequestManagedBy = Literal["api", "manifest"]

OBJECT_DERIVE_RULES_REQUEST_MANAGED_BY_VALUES: set[ObjectDeriveRulesRequestManagedBy] = {
    "api",
    "manifest",
}


def check_object_derive_rules_request_managed_by(value: str) -> ObjectDeriveRulesRequestManagedBy:
    if value in OBJECT_DERIVE_RULES_REQUEST_MANAGED_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_DERIVE_RULES_REQUEST_MANAGED_BY_VALUES!r}")
