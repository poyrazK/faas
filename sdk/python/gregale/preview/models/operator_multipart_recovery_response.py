from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.operator_multipart_recovery_response_cooldown_reason import (
    OperatorMultipartRecoveryResponseCooldownReason,
    check_operator_multipart_recovery_response_cooldown_reason,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.operator_multipart_recovery_item import OperatorMultipartRecoveryItem


T = TypeVar("T", bound="OperatorMultipartRecoveryResponse")


@_attrs_define
class OperatorMultipartRecoveryResponse:
    """One page of the multipart recovery queue for a storage backend."""

    backend_id: str
    items: list[OperatorMultipartRecoveryItem]
    next_offset: int | Unset = UNSET
    cooldown_until: datetime.datetime | Unset = UNSET
    """Time at which a worker can next claim the throttled backend's recovery slot."""
    cooldown_reason: OperatorMultipartRecoveryResponseCooldownReason | Unset = UNSET
    """Reason for the backend recovery cooldown."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        backend_id = self.backend_id

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_offset = self.next_offset

        cooldown_until: str | Unset = UNSET
        if not isinstance(self.cooldown_until, Unset):
            cooldown_until = self.cooldown_until.isoformat()

        cooldown_reason: str | Unset = UNSET
        if not isinstance(self.cooldown_reason, Unset):
            cooldown_reason = self.cooldown_reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "backend_id": backend_id,
                "items": items,
            }
        )
        if next_offset is not UNSET:
            field_dict["next_offset"] = next_offset
        if cooldown_until is not UNSET:
            field_dict["cooldown_until"] = cooldown_until
        if cooldown_reason is not UNSET:
            field_dict["cooldown_reason"] = cooldown_reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.operator_multipart_recovery_item import OperatorMultipartRecoveryItem

        d = dict(src_dict)
        backend_id = d.pop("backend_id")

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = OperatorMultipartRecoveryItem.from_dict(items_item_data)

            items.append(items_item)

        next_offset = d.pop("next_offset", UNSET)

        _cooldown_until = d.pop("cooldown_until", UNSET)
        cooldown_until: datetime.datetime | Unset
        if isinstance(_cooldown_until, Unset):
            cooldown_until = UNSET
        else:
            cooldown_until = datetime.datetime.fromisoformat(_cooldown_until)

        _cooldown_reason = d.pop("cooldown_reason", UNSET)
        cooldown_reason: OperatorMultipartRecoveryResponseCooldownReason | Unset
        if isinstance(_cooldown_reason, Unset):
            cooldown_reason = UNSET
        else:
            cooldown_reason = check_operator_multipart_recovery_response_cooldown_reason(_cooldown_reason)

        operator_multipart_recovery_response = cls(
            backend_id=backend_id,
            items=items,
            next_offset=next_offset,
            cooldown_until=cooldown_until,
            cooldown_reason=cooldown_reason,
        )

        operator_multipart_recovery_response.additional_properties = d
        return operator_multipart_recovery_response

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
