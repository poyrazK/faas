from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_regression_customer_rollback_status import (
    RouteRegressionCustomerRollbackStatus,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_regression_customer_sample import RouteRegressionCustomerSample


T = TypeVar("T", bound="RouteRegressionCustomer")


@_attrs_define
class RouteRegressionCustomer:
    """
    Attributes:
        customer_id (UUID):
        baseline (RouteRegressionCustomerSample):
        affected (RouteRegressionCustomerSample):
        rollback (RouteRegressionCustomerSample | Unset):
        rollback_status (RouteRegressionCustomerRollbackStatus | Unset):
        rollback_until (datetime.datetime | Unset): End of the settled window used for this customer sample.
    """

    customer_id: UUID
    baseline: RouteRegressionCustomerSample
    affected: RouteRegressionCustomerSample
    rollback: RouteRegressionCustomerSample | Unset = UNSET
    rollback_status: RouteRegressionCustomerRollbackStatus | Unset = UNSET
    rollback_until: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customer_id = str(self.customer_id)

        baseline = self.baseline.to_dict()

        affected = self.affected.to_dict()

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        rollback_status: str | Unset = UNSET
        if not isinstance(self.rollback_status, Unset):
            rollback_status = self.rollback_status.value

        rollback_until: str | Unset = UNSET
        if not isinstance(self.rollback_until, Unset):
            rollback_until = self.rollback_until.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customer_id": customer_id,
                "baseline": baseline,
                "affected": affected,
            }
        )
        if rollback is not UNSET:
            field_dict["rollback"] = rollback
        if rollback_status is not UNSET:
            field_dict["rollback_status"] = rollback_status
        if rollback_until is not UNSET:
            field_dict["rollback_until"] = rollback_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_regression_customer_sample import (
            RouteRegressionCustomerSample,
        )

        d = dict(src_dict)
        customer_id = UUID(d.pop("customer_id"))

        baseline = RouteRegressionCustomerSample.from_dict(d.pop("baseline"))

        affected = RouteRegressionCustomerSample.from_dict(d.pop("affected"))

        _rollback = d.pop("rollback", UNSET)
        rollback: RouteRegressionCustomerSample | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = RouteRegressionCustomerSample.from_dict(_rollback)

        _rollback_status = d.pop("rollback_status", UNSET)
        rollback_status: RouteRegressionCustomerRollbackStatus | Unset
        if isinstance(_rollback_status, Unset):
            rollback_status = UNSET
        else:
            rollback_status = RouteRegressionCustomerRollbackStatus(_rollback_status)

        _rollback_until = d.pop("rollback_until", UNSET)
        rollback_until: datetime.datetime | Unset
        if isinstance(_rollback_until, Unset):
            rollback_until = UNSET
        else:
            rollback_until = datetime.datetime.fromisoformat(_rollback_until)

        route_regression_customer = cls(
            customer_id=customer_id,
            baseline=baseline,
            affected=affected,
            rollback=rollback,
            rollback_status=rollback_status,
            rollback_until=rollback_until,
        )

        route_regression_customer.additional_properties = d
        return route_regression_customer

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
