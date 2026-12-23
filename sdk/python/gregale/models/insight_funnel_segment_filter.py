from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..models.insight_funnel_segment_filter_kind import (
    InsightFunnelSegmentFilterKind,
    check_insight_funnel_segment_filter_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightFunnelSegmentFilter")


@_attrs_define
class InsightFunnelSegmentFilter:
    """Selects the returned segment using the same property on the matched funnel entry event."""

    property_: str
    kind: InsightFunnelSegmentFilterKind
    value: str | Unset = UNSET
    """Exact value for the value kind."""
    exclude_values: list[str] | Unset = UNSET
    """Explicit segment values excluded from the other bucket."""

    def to_dict(self) -> dict[str, Any]:
        property_ = self.property_

        kind: str = self.kind

        value = self.value

        exclude_values: list[str] | Unset = UNSET
        if not isinstance(self.exclude_values, Unset):
            exclude_values = self.exclude_values

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "property": property_,
                "kind": kind,
            }
        )
        if value is not UNSET:
            field_dict["value"] = value
        if exclude_values is not UNSET:
            field_dict["exclude_values"] = exclude_values

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        property_ = d.pop("property")

        kind = check_insight_funnel_segment_filter_kind(d.pop("kind"))

        value = d.pop("value", UNSET)

        exclude_values = cast(list[str], d.pop("exclude_values", UNSET))

        insight_funnel_segment_filter = cls(
            property_=property_,
            kind=kind,
            value=value,
            exclude_values=exclude_values,
        )

        return insight_funnel_segment_filter
