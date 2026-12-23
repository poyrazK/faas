from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_funnel_drop_off_result import InsightFunnelDropOffResult


T = TypeVar("T", bound="ReleaseFunnelDropOffComparison")


@_attrs_define
class ReleaseFunnelDropOffComparison:
    """Release funnel drop off comparison."""

    before: InsightFunnelDropOffResult
    """Insight funnel drop off result."""
    after: InsightFunnelDropOffResult
    """Insight funnel drop off result."""
    analyzed_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        before = self.before.to_dict()

        after = self.after.to_dict()

        analyzed_at = self.analyzed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "before": before,
                "after": after,
                "analyzed_at": analyzed_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_drop_off_result import InsightFunnelDropOffResult

        d = dict(src_dict)
        before = InsightFunnelDropOffResult.from_dict(d.pop("before"))

        after = InsightFunnelDropOffResult.from_dict(d.pop("after"))

        analyzed_at = datetime.datetime.fromisoformat(d.pop("analyzed_at"))

        release_funnel_drop_off_comparison = cls(
            before=before,
            after=after,
            analyzed_at=analyzed_at,
        )

        release_funnel_drop_off_comparison.additional_properties = d
        return release_funnel_drop_off_comparison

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
