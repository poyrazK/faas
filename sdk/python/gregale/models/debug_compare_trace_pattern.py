from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.debug_compare_trace_pattern_kind import (
    DebugCompareTracePatternKind,
    check_debug_compare_trace_pattern_kind,
)

if TYPE_CHECKING:
    from ..models.debug_compare_trace_occurrences import DebugCompareTraceOccurrences


T = TypeVar("T", bound="DebugCompareTracePattern")


@_attrs_define
class DebugCompareTracePattern:
    """A slow-request trace pattern and its observed occurrences on each comparison side."""

    kind: DebugCompareTracePatternKind
    baseline: DebugCompareTraceOccurrences
    """A count of matching traces and an example request identifier when available."""
    target: DebugCompareTraceOccurrences
    """A count of matching traces and an example request identifier when available."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        baseline = self.baseline.to_dict()

        target = self.target.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "baseline": baseline,
                "target": target,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_trace_occurrences import DebugCompareTraceOccurrences

        d = dict(src_dict)
        kind = check_debug_compare_trace_pattern_kind(d.pop("kind"))

        baseline = DebugCompareTraceOccurrences.from_dict(d.pop("baseline"))

        target = DebugCompareTraceOccurrences.from_dict(d.pop("target"))

        debug_compare_trace_pattern = cls(
            kind=kind,
            baseline=baseline,
            target=target,
        )

        debug_compare_trace_pattern.additional_properties = d
        return debug_compare_trace_pattern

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
