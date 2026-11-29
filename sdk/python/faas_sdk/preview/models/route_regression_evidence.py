from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_regression_customer_impact import RouteRegressionCustomerImpact
    from ..models.route_regression_rollback import RouteRegressionRollback
    from ..models.route_regression_snapshot import RouteRegressionSnapshot


T = TypeVar("T", bound="RouteRegressionEvidence")


@_attrs_define
class RouteRegressionEvidence:
    """
    Attributes:
        deployment_id (UUID):
        first (RouteRegressionSnapshot):
        updates (list[RouteRegressionSnapshot]):
        superseded_at (datetime.datetime | Unset):
        superseded_by_deployment_id (UUID | Unset):
        rollback (RouteRegressionRollback | Unset): Verification of the first full settled production window after a
            completed rollback.
        customer_impact (RouteRegressionCustomerImpact | Unset):
    """

    deployment_id: UUID
    first: RouteRegressionSnapshot
    updates: list[RouteRegressionSnapshot]
    superseded_at: datetime.datetime | Unset = UNSET
    superseded_by_deployment_id: UUID | Unset = UNSET
    rollback: RouteRegressionRollback | Unset = UNSET
    customer_impact: RouteRegressionCustomerImpact | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        first = self.first.to_dict()

        updates = []
        for updates_item_data in self.updates:
            updates_item = updates_item_data.to_dict()
            updates.append(updates_item)

        superseded_at: str | Unset = UNSET
        if not isinstance(self.superseded_at, Unset):
            superseded_at = self.superseded_at.isoformat()

        superseded_by_deployment_id: str | Unset = UNSET
        if not isinstance(self.superseded_by_deployment_id, Unset):
            superseded_by_deployment_id = str(self.superseded_by_deployment_id)

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        customer_impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.customer_impact, Unset):
            customer_impact = self.customer_impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "first": first,
                "updates": updates,
            }
        )
        if superseded_at is not UNSET:
            field_dict["superseded_at"] = superseded_at
        if superseded_by_deployment_id is not UNSET:
            field_dict["superseded_by_deployment_id"] = superseded_by_deployment_id
        if rollback is not UNSET:
            field_dict["rollback"] = rollback
        if customer_impact is not UNSET:
            field_dict["customer_impact"] = customer_impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_regression_customer_impact import (
            RouteRegressionCustomerImpact,
        )
        from ..models.route_regression_rollback import RouteRegressionRollback
        from ..models.route_regression_snapshot import RouteRegressionSnapshot

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        first = RouteRegressionSnapshot.from_dict(d.pop("first"))

        updates = []
        _updates = d.pop("updates")
        for updates_item_data in _updates:
            updates_item = RouteRegressionSnapshot.from_dict(updates_item_data)

            updates.append(updates_item)

        _superseded_at = d.pop("superseded_at", UNSET)
        superseded_at: datetime.datetime | Unset
        if isinstance(_superseded_at, Unset):
            superseded_at = UNSET
        else:
            superseded_at = datetime.datetime.fromisoformat(_superseded_at)

        _superseded_by_deployment_id = d.pop("superseded_by_deployment_id", UNSET)
        superseded_by_deployment_id: UUID | Unset
        if isinstance(_superseded_by_deployment_id, Unset):
            superseded_by_deployment_id = UNSET
        else:
            superseded_by_deployment_id = UUID(_superseded_by_deployment_id)

        _rollback = d.pop("rollback", UNSET)
        rollback: RouteRegressionRollback | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = RouteRegressionRollback.from_dict(_rollback)

        _customer_impact = d.pop("customer_impact", UNSET)
        customer_impact: RouteRegressionCustomerImpact | Unset
        if isinstance(_customer_impact, Unset):
            customer_impact = UNSET
        else:
            customer_impact = RouteRegressionCustomerImpact.from_dict(_customer_impact)

        route_regression_evidence = cls(
            deployment_id=deployment_id,
            first=first,
            updates=updates,
            superseded_at=superseded_at,
            superseded_by_deployment_id=superseded_by_deployment_id,
            rollback=rollback,
            customer_impact=customer_impact,
        )

        route_regression_evidence.additional_properties = d
        return route_regression_evidence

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
