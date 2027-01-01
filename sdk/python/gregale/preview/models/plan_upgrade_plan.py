from typing import Literal

PlanUpgradePlan = Literal["hobby", "pro", "scale"]

PLAN_UPGRADE_PLAN_VALUES: set[PlanUpgradePlan] = {
    "hobby",
    "pro",
    "scale",
}


def check_plan_upgrade_plan(value: str) -> PlanUpgradePlan:
    if value in PLAN_UPGRADE_PLAN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLAN_UPGRADE_PLAN_VALUES!r}")
