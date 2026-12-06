from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.secret_rotation_item import SecretRotationItem


T = TypeVar("T", bound="SecretRotationReportResponse")


@_attrs_define
class SecretRotationReportResponse:
    """Keys with a rotation policy, most overdue first."""

    items: list[SecretRotationItem]
    overdue: int
    """How many keys are overdue."""
    due_soon: int
    """How many keys are due within seven days."""
    truncated: bool | Unset = UNSET
    """Set when the owner has more app secrets than a report reads (20,000); keys past them are missing."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        overdue = self.overdue

        due_soon = self.due_soon

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
                "overdue": overdue,
                "due_soon": due_soon,
            }
        )
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_rotation_item import SecretRotationItem

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = SecretRotationItem.from_dict(items_item_data)

            items.append(items_item)

        overdue = d.pop("overdue")

        due_soon = d.pop("due_soon")

        truncated = d.pop("truncated", UNSET)

        secret_rotation_report_response = cls(
            items=items,
            overdue=overdue,
            due_soon=due_soon,
            truncated=truncated,
        )

        secret_rotation_report_response.additional_properties = d
        return secret_rotation_report_response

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
