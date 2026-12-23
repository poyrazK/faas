from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseRecoveryValidationSegmentCounts")


@_attrs_define
class ReleaseRecoveryValidationSegmentCounts:
    """Release recovery validation segment counts."""

    reached_step: int
    """Accounts that reached the measured step in this segment."""
    hit_path: int
    """Accounts whose next event matched the original drop-off path."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        reached_step = self.reached_step

        hit_path = self.hit_path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "reached_step": reached_step,
                "hit_path": hit_path,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        reached_step = d.pop("reached_step")

        hit_path = d.pop("hit_path")

        release_recovery_validation_segment_counts = cls(
            reached_step=reached_step,
            hit_path=hit_path,
        )

        release_recovery_validation_segment_counts.additional_properties = d
        return release_recovery_validation_segment_counts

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
