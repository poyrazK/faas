from typing import Literal

FinancialCostGroupKind = Literal["account", "automation", "deleted", "job", "member", "none", "project"]

FINANCIAL_COST_GROUP_KIND_VALUES: set[FinancialCostGroupKind] = {
    "account",
    "automation",
    "deleted",
    "job",
    "member",
    "none",
    "project",
}


def check_financial_cost_group_kind(value: str) -> FinancialCostGroupKind:
    if value in FINANCIAL_COST_GROUP_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FINANCIAL_COST_GROUP_KIND_VALUES!r}")
