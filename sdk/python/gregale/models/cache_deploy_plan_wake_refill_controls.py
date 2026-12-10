from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.cache_wake_refill_control import CacheWakeRefillControl


T = TypeVar("T", bound="CacheDeployPlanWakeRefillControls")


@_attrs_define
class CacheDeployPlanWakeRefillControls:
    """Per-rule after-wake settings keyed by cache rule ID."""

    additional_properties: dict[str, CacheWakeRefillControl] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:

        field_dict: dict[str, Any] = {}
        for prop_name, prop in self.additional_properties.items():
            field_dict[prop_name] = prop.to_dict()

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_wake_refill_control import CacheWakeRefillControl

        d = dict(src_dict)
        cache_deploy_plan_wake_refill_controls = cls()

        additional_properties = {}
        for prop_name, prop_dict in d.items():
            additional_property = CacheWakeRefillControl.from_dict(prop_dict)

            additional_properties[prop_name] = additional_property

        cache_deploy_plan_wake_refill_controls.additional_properties = additional_properties
        return cache_deploy_plan_wake_refill_controls

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> CacheWakeRefillControl:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: CacheWakeRefillControl) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
