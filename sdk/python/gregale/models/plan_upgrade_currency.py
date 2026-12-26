from typing import Literal

PlanUpgradeCurrency = Literal["usd"]

PLAN_UPGRADE_CURRENCY_VALUES: set[PlanUpgradeCurrency] = {
    "usd",
}


def check_plan_upgrade_currency(value: str) -> PlanUpgradeCurrency:
    if value in PLAN_UPGRADE_CURRENCY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLAN_UPGRADE_CURRENCY_VALUES!r}")
