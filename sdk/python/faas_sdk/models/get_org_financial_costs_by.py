from typing import Literal

GetOrgFinancialCostsBy = Literal["creator", "deployer", "project"]

GET_ORG_FINANCIAL_COSTS_BY_VALUES: set[GetOrgFinancialCostsBy] = {
    "creator",
    "deployer",
    "project",
}


def check_get_org_financial_costs_by(value: str) -> GetOrgFinancialCostsBy:
    if value in GET_ORG_FINANCIAL_COSTS_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_ORG_FINANCIAL_COSTS_BY_VALUES!r}")
