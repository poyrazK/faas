from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter
    from ..models.release_recovery_validation_segment_counts import ReleaseRecoveryValidationSegmentCounts


T = TypeVar("T", bound="ReleaseRecoveryValidationSegment")


@_attrs_define
class ReleaseRecoveryValidationSegment:
    """Release recovery validation segment."""

    filter_: InsightFunnelSegmentFilter
    """Selects the returned segment using the same property on the matched funnel entry event."""
    before: ReleaseRecoveryValidationSegmentCounts
    """Release recovery validation segment counts."""
    after: ReleaseRecoveryValidationSegmentCounts
    """Release recovery validation segment counts."""
    drop_off_change_pp: float | Unset = UNSET
    """After minus before drop-off rate in percentage points when both rates are defined. Positive values indicate
    increased drop-off."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        filter_ = self.filter_.to_dict()

        before = self.before.to_dict()

        after = self.after.to_dict()

        drop_off_change_pp = self.drop_off_change_pp

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "filter": filter_,
                "before": before,
                "after": after,
            }
        )
        if drop_off_change_pp is not UNSET:
            field_dict["drop_off_change_pp"] = drop_off_change_pp

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter
        from ..models.release_recovery_validation_segment_counts import ReleaseRecoveryValidationSegmentCounts

        d = dict(src_dict)
        filter_ = InsightFunnelSegmentFilter.from_dict(d.pop("filter"))

        before = ReleaseRecoveryValidationSegmentCounts.from_dict(d.pop("before"))

        after = ReleaseRecoveryValidationSegmentCounts.from_dict(d.pop("after"))

        drop_off_change_pp = d.pop("drop_off_change_pp", UNSET)

        release_recovery_validation_segment = cls(
            filter_=filter_,
            before=before,
            after=after,
            drop_off_change_pp=drop_off_change_pp,
        )

        release_recovery_validation_segment.additional_properties = d
        return release_recovery_validation_segment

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
