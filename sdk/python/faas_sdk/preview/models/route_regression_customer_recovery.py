from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_regression_customer_recovery_reason import (
    RouteRegressionCustomerRecoveryReason,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_regression_identity_coverage import (
        RouteRegressionIdentityCoverage,
    )


T = TypeVar("T", bound="RouteRegressionCustomerRecovery")


@_attrs_define
class RouteRegressionCustomerRecovery:
    """
    Attributes:
        recovered (int):
        still_affected (int):
        unverified (int):
        coverage (RouteRegressionIdentityCoverage | Unset):
        reason (RouteRegressionCustomerRecoveryReason | Unset):
    """

    recovered: int
    still_affected: int
    unverified: int
    coverage: RouteRegressionIdentityCoverage | Unset = UNSET
    reason: RouteRegressionCustomerRecoveryReason | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        recovered = self.recovered

        still_affected = self.still_affected

        unverified = self.unverified

        coverage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.coverage, Unset):
            coverage = self.coverage.to_dict()

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason.value

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "recovered": recovered,
                "still_affected": still_affected,
                "unverified": unverified,
            }
        )
        if coverage is not UNSET:
            field_dict["coverage"] = coverage
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_regression_identity_coverage import (
            RouteRegressionIdentityCoverage,
        )

        d = dict(src_dict)
        recovered = d.pop("recovered")

        still_affected = d.pop("still_affected")

        unverified = d.pop("unverified")

        _coverage = d.pop("coverage", UNSET)
        coverage: RouteRegressionIdentityCoverage | Unset
        if isinstance(_coverage, Unset):
            coverage = UNSET
        else:
            coverage = RouteRegressionIdentityCoverage.from_dict(_coverage)

        _reason = d.pop("reason", UNSET)
        reason: RouteRegressionCustomerRecoveryReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = RouteRegressionCustomerRecoveryReason(_reason)

        route_regression_customer_recovery = cls(
            recovered=recovered,
            still_affected=still_affected,
            unverified=unverified,
            coverage=coverage,
            reason=reason,
        )

        route_regression_customer_recovery.additional_properties = d
        return route_regression_customer_recovery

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
