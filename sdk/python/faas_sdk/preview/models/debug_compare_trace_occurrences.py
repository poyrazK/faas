from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugCompareTraceOccurrences")


@_attrs_define
class DebugCompareTraceOccurrences:
    """A count of matching traces and an example request identifier when available."""

    traces: int
    """Usable traces with this kind on the recorded critical path. A trace may match more than one kind."""
    example_request_id: UUID | Unset = UNSET
    """One inspected request for opening the request evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        traces = self.traces

        example_request_id: str | Unset = UNSET
        if not isinstance(self.example_request_id, Unset):
            example_request_id = str(self.example_request_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "traces": traces,
            }
        )
        if example_request_id is not UNSET:
            field_dict["example_request_id"] = example_request_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        traces = d.pop("traces")

        _example_request_id = d.pop("example_request_id", UNSET)
        example_request_id: UUID | Unset
        if isinstance(_example_request_id, Unset):
            example_request_id = UNSET
        else:
            example_request_id = UUID(_example_request_id)

        debug_compare_trace_occurrences = cls(
            traces=traces,
            example_request_id=example_request_id,
        )

        debug_compare_trace_occurrences.additional_properties = d
        return debug_compare_trace_occurrences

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
