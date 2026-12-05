from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SaveReleasePerformanceSnapshotRequest")


@_attrs_define
class SaveReleasePerformanceSnapshotRequest:
    """A release comparison and optional trace comparisons, with their snapshot proofs intact."""

    comparison: Any
    """Original comparison JSON, including timestamp strings and snapshot_proof."""
    trace_comparisons: list[Any] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison = self.comparison

        trace_comparisons: list[Any] | Unset = UNSET
        if not isinstance(self.trace_comparisons, Unset):
            trace_comparisons = self.trace_comparisons

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison": comparison,
            }
        )
        if trace_comparisons is not UNSET:
            field_dict["trace_comparisons"] = trace_comparisons

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        comparison = d.pop("comparison")

        trace_comparisons = cast(list[Any], d.pop("trace_comparisons", UNSET))

        save_release_performance_snapshot_request = cls(
            comparison=comparison,
            trace_comparisons=trace_comparisons,
        )

        save_release_performance_snapshot_request.additional_properties = d
        return save_release_performance_snapshot_request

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
