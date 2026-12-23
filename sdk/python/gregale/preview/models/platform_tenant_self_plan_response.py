from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.platform_tenant_self_plan import PlatformTenantSelfPlan
    from ..models.platform_tenant_self_plan_change import PlatformTenantSelfPlanChange


T = TypeVar("T", bound="PlatformTenantSelfPlanResponse")


@_attrs_define
class PlatformTenantSelfPlanResponse:
    """The tenant's plan, any pending change and the plans it may pick."""

    can_change: bool
    """False while the tenant is on a plan the owner did not offer; only the owner moves it then."""
    offered: list[PlatformTenantSelfPlan]
    """Plans the tenant may pick, smallest first; empty when it cannot change."""
    current: PlatformTenantSelfPlan | Unset = UNSET
    """A plan as its tenant sees it."""
    pending_change: PlatformTenantSelfPlanChange | Unset = UNSET
    """A tenant's plan change: an upgrade applies from the next minute, a downgrade from the next UTC month, and a
    cancel drops a pending downgrade."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        can_change = self.can_change

        offered = []
        for offered_item_data in self.offered:
            offered_item = offered_item_data.to_dict()
            offered.append(offered_item)

        current: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current, Unset):
            current = self.current.to_dict()

        pending_change: dict[str, Any] | Unset = UNSET
        if not isinstance(self.pending_change, Unset):
            pending_change = self.pending_change.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "can_change": can_change,
                "offered": offered,
            }
        )
        if current is not UNSET:
            field_dict["current"] = current
        if pending_change is not UNSET:
            field_dict["pending_change"] = pending_change

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.platform_tenant_self_plan import PlatformTenantSelfPlan
        from ..models.platform_tenant_self_plan_change import PlatformTenantSelfPlanChange

        d = dict(src_dict)
        can_change = d.pop("can_change")

        offered = []
        _offered = d.pop("offered")
        for offered_item_data in _offered:
            offered_item = PlatformTenantSelfPlan.from_dict(offered_item_data)

            offered.append(offered_item)

        _current = d.pop("current", UNSET)
        current: PlatformTenantSelfPlan | Unset
        if isinstance(_current, Unset):
            current = UNSET
        else:
            current = PlatformTenantSelfPlan.from_dict(_current)

        _pending_change = d.pop("pending_change", UNSET)
        pending_change: PlatformTenantSelfPlanChange | Unset
        if isinstance(_pending_change, Unset):
            pending_change = UNSET
        else:
            pending_change = PlatformTenantSelfPlanChange.from_dict(_pending_change)

        platform_tenant_self_plan_response = cls(
            can_change=can_change,
            offered=offered,
            current=current,
            pending_change=pending_change,
        )

        platform_tenant_self_plan_response.additional_properties = d
        return platform_tenant_self_plan_response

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
