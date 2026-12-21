from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_self_plan_change_kind import (
    PlatformTenantSelfPlanChangeKind,
    check_platform_tenant_self_plan_change_kind,
)

T = TypeVar("T", bound="PlatformTenantSelfPlanChange")


@_attrs_define
class PlatformTenantSelfPlanChange:
    """A tenant's plan change: an upgrade applies from the next minute, a downgrade from the next UTC month, and a cancel
    drops a pending downgrade.

    """

    plan_id: UUID
    plan_name: str
    kind: PlatformTenantSelfPlanChangeKind
    effective_from: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan_id = str(self.plan_id)

        plan_name = self.plan_name

        kind: str = self.kind

        effective_from = self.effective_from.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan_id": plan_id,
                "plan_name": plan_name,
                "kind": kind,
                "effective_from": effective_from,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        plan_id = UUID(d.pop("plan_id"))

        plan_name = d.pop("plan_name")

        kind = check_platform_tenant_self_plan_change_kind(d.pop("kind"))

        effective_from = datetime.datetime.fromisoformat(d.pop("effective_from"))

        platform_tenant_self_plan_change = cls(
            plan_id=plan_id,
            plan_name=plan_name,
            kind=kind,
            effective_from=effective_from,
        )

        platform_tenant_self_plan_change.additional_properties = d
        return platform_tenant_self_plan_change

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
