from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.canary_cache_recovery_action import CanaryCacheRecoveryAction, check_canary_cache_recovery_action

T = TypeVar("T", bound="CanaryCacheRecovery")


@_attrs_define
class CanaryCacheRecovery:
    """One recovery choice for a failed preparation on this release."""

    hold_id: UUID
    action: CanaryCacheRecoveryAction
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        hold_id = str(self.hold_id)

        action: str = self.action

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "hold_id": hold_id,
                "action": action,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        hold_id = UUID(d.pop("hold_id"))

        action = check_canary_cache_recovery_action(d.pop("action"))

        canary_cache_recovery = cls(
            hold_id=hold_id,
            action=action,
        )

        canary_cache_recovery.additional_properties = d
        return canary_cache_recovery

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
