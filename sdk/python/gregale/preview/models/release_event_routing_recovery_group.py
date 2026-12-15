from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt
    from ..models.release_event_recovery_target import ReleaseEventRecoveryTarget


T = TypeVar("T", bound="ReleaseEventRoutingRecoveryGroup")


@_attrs_define
class ReleaseEventRoutingRecoveryGroup:
    """A group of related approved jobs in the incident recovery history."""

    target: ReleaseEventRecoveryTarget
    """A restored subscription eligible to receive recovered events."""
    receipts: list[ReleaseEventRecoveryReceipt]
    selection: str
    """Identifies the exact receipts in this group for approval."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target = self.target.to_dict()

        receipts = []
        for receipts_item_data in self.receipts:
            receipts_item = receipts_item_data.to_dict()
            receipts.append(receipts_item)

        selection = self.selection

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "target": target,
                "receipts": receipts,
                "selection": selection,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt
        from ..models.release_event_recovery_target import ReleaseEventRecoveryTarget

        d = dict(src_dict)
        target = ReleaseEventRecoveryTarget.from_dict(d.pop("target"))

        receipts = []
        _receipts = d.pop("receipts")
        for receipts_item_data in _receipts:
            receipts_item = ReleaseEventRecoveryReceipt.from_dict(receipts_item_data)

            receipts.append(receipts_item)

        selection = d.pop("selection")

        release_event_routing_recovery_group = cls(
            target=target,
            receipts=receipts,
            selection=selection,
        )

        release_event_routing_recovery_group.additional_properties = d
        return release_event_routing_recovery_group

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
