from typing import Literal

ObjectDeriveRuleManagedBy = Literal["api", "manifest"]

OBJECT_DERIVE_RULE_MANAGED_BY_VALUES: set[ObjectDeriveRuleManagedBy] = {
    "api",
    "manifest",
}


def check_object_derive_rule_managed_by(value: str) -> ObjectDeriveRuleManagedBy:
    if value in OBJECT_DERIVE_RULE_MANAGED_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_DERIVE_RULE_MANAGED_BY_VALUES!r}")
