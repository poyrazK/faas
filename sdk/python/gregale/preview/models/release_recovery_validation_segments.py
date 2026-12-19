from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_recovery_validation_segment import ReleaseRecoveryValidationSegment


T = TypeVar("T", bound="ReleaseRecoveryValidationSegments")


@_attrs_define
class ReleaseRecoveryValidationSegments:
    """Release recovery validation segments."""

    property_: str
    """Entry event property used by the saved release review."""
    rows: list[ReleaseRecoveryValidationSegment]
    """Segments ordered by largest increase in drop-off first. Segments missing a rate follow the measured changes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        property_ = self.property_

        rows = []
        for rows_item_data in self.rows:
            rows_item = rows_item_data.to_dict()
            rows.append(rows_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "property": property_,
                "rows": rows,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_recovery_validation_segment import ReleaseRecoveryValidationSegment

        d = dict(src_dict)
        property_ = d.pop("property")

        rows = []
        _rows = d.pop("rows")
        for rows_item_data in _rows:
            rows_item = ReleaseRecoveryValidationSegment.from_dict(rows_item_data)

            rows.append(rows_item)

        release_recovery_validation_segments = cls(
            property_=property_,
            rows=rows,
        )

        release_recovery_validation_segments.additional_properties = d
        return release_recovery_validation_segments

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
