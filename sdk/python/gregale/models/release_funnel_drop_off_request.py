from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseFunnelDropOffRequest")


@_attrs_define
class ReleaseFunnelDropOffRequest:
    """Release funnel drop off request."""

    step: int
    """One-based step with a following step."""
    segment_index: int | Unset = UNSET
    """Zero-based index in the saved release review's segment rows."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        step = self.step

        segment_index = self.segment_index

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "step": step,
            }
        )
        if segment_index is not UNSET:
            field_dict["segment_index"] = segment_index

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        step = d.pop("step")

        segment_index = d.pop("segment_index", UNSET)

        release_funnel_drop_off_request = cls(
            step=step,
            segment_index=segment_index,
        )

        release_funnel_drop_off_request.additional_properties = d
        return release_funnel_drop_off_request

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
