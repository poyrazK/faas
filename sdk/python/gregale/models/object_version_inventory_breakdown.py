from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ObjectVersionInventoryBreakdown")


@_attrs_define
class ObjectVersionInventoryBreakdown:
    """Classified storage bytes from the same completed inventory as inventory_observed_at. Omitted when any data version
    could not be classified.

    """

    current_bytes: int
    """Bytes in current object data versions."""
    retained_version_bytes: int
    """Bytes in noncurrent object data versions."""
    delete_marker_bytes: int
    """Delete marker overhead counted toward storage."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        current_bytes = self.current_bytes

        retained_version_bytes = self.retained_version_bytes

        delete_marker_bytes = self.delete_marker_bytes

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "current_bytes": current_bytes,
                "retained_version_bytes": retained_version_bytes,
                "delete_marker_bytes": delete_marker_bytes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        current_bytes = d.pop("current_bytes")

        retained_version_bytes = d.pop("retained_version_bytes")

        delete_marker_bytes = d.pop("delete_marker_bytes")

        object_version_inventory_breakdown = cls(
            current_bytes=current_bytes,
            retained_version_bytes=retained_version_bytes,
            delete_marker_bytes=delete_marker_bytes,
        )

        object_version_inventory_breakdown.additional_properties = d
        return object_version_inventory_breakdown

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
