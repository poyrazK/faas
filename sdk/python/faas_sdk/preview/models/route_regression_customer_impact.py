from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_regression_customer_summary_group_by import (
    RouteRegressionCustomerSummaryGroupBy,
    check_route_regression_customer_summary_group_by,
)
from ..models.route_regression_customer_summary_status import (
    RouteRegressionCustomerSummaryStatus,
    check_route_regression_customer_summary_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_regression_customer import RouteRegressionCustomer
    from ..models.route_regression_customer_recovery import RouteRegressionCustomerRecovery
    from ..models.route_regression_identity_coverage import RouteRegressionIdentityCoverage


T = TypeVar("T", bound="RouteRegressionCustomerImpact")


@_attrs_define
class RouteRegressionCustomerImpact:
    """Which customers a route latency regression affected."""

    group_by: RouteRegressionCustomerSummaryGroupBy
    status: RouteRegressionCustomerSummaryStatus
    comparable_customers: int
    affected_customers: int
    baseline: RouteRegressionIdentityCoverage | Unset = UNSET
    """How many affected requests could be tied to a customer."""
    affected: RouteRegressionIdentityCoverage | Unset = UNSET
    """How many affected requests could be tied to a customer."""
    details_truncated: bool | Unset = UNSET
    recovery: RouteRegressionCustomerRecovery | Unset = UNSET
    """Whether affected customers recovered after the regression ended."""
    customers: list[RouteRegressionCustomer] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        group_by: str = self.group_by

        status: str = self.status

        comparable_customers = self.comparable_customers

        affected_customers = self.affected_customers

        baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline, Unset):
            baseline = self.baseline.to_dict()

        affected: dict[str, Any] | Unset = UNSET
        if not isinstance(self.affected, Unset):
            affected = self.affected.to_dict()

        details_truncated = self.details_truncated

        recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recovery, Unset):
            recovery = self.recovery.to_dict()

        customers: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.customers, Unset):
            customers = []
            for customers_item_data in self.customers:
                customers_item = customers_item_data.to_dict()
                customers.append(customers_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "group_by": group_by,
                "status": status,
                "comparable_customers": comparable_customers,
                "affected_customers": affected_customers,
            }
        )
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if affected is not UNSET:
            field_dict["affected"] = affected
        if details_truncated is not UNSET:
            field_dict["details_truncated"] = details_truncated
        if recovery is not UNSET:
            field_dict["recovery"] = recovery
        if customers is not UNSET:
            field_dict["customers"] = customers

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_regression_customer import RouteRegressionCustomer
        from ..models.route_regression_customer_recovery import RouteRegressionCustomerRecovery
        from ..models.route_regression_identity_coverage import RouteRegressionIdentityCoverage

        d = dict(src_dict)
        group_by = check_route_regression_customer_summary_group_by(d.pop("group_by"))

        status = check_route_regression_customer_summary_status(d.pop("status"))

        comparable_customers = d.pop("comparable_customers")

        affected_customers = d.pop("affected_customers")

        _baseline = d.pop("baseline", UNSET)
        baseline: RouteRegressionIdentityCoverage | Unset
        if isinstance(_baseline, Unset):
            baseline = UNSET
        else:
            baseline = RouteRegressionIdentityCoverage.from_dict(_baseline)

        _affected = d.pop("affected", UNSET)
        affected: RouteRegressionIdentityCoverage | Unset
        if isinstance(_affected, Unset):
            affected = UNSET
        else:
            affected = RouteRegressionIdentityCoverage.from_dict(_affected)

        details_truncated = d.pop("details_truncated", UNSET)

        _recovery = d.pop("recovery", UNSET)
        recovery: RouteRegressionCustomerRecovery | Unset
        if isinstance(_recovery, Unset):
            recovery = UNSET
        else:
            recovery = RouteRegressionCustomerRecovery.from_dict(_recovery)

        _customers = d.pop("customers", UNSET)
        customers: list[RouteRegressionCustomer] | Unset = UNSET
        if _customers is not UNSET:
            customers = []
            for customers_item_data in _customers:
                customers_item = RouteRegressionCustomer.from_dict(customers_item_data)

                customers.append(customers_item)

        route_regression_customer_impact = cls(
            group_by=group_by,
            status=status,
            comparable_customers=comparable_customers,
            affected_customers=affected_customers,
            baseline=baseline,
            affected=affected,
            details_truncated=details_truncated,
            recovery=recovery,
            customers=customers,
        )

        route_regression_customer_impact.additional_properties = d
        return route_regression_customer_impact

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
