from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.retention_alert_segment_kind import RetentionAlertSegmentKind, check_retention_alert_segment_kind
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.retention_alert_segment_counts import RetentionAlertSegmentCounts


T = TypeVar("T", bound="RetentionAlertSegment")


@_attrs_define
class RetentionAlertSegment:
    """Retention alert segment."""

    kind: RetentionAlertSegmentKind
    current: RetentionAlertSegmentCounts
    """Retention alert segment counts."""
    previous: RetentionAlertSegmentCounts
    """Retention alert segment counts."""
    contribution: float
    """The segment's contribution to the overall drop as a fraction."""
    within_segment: float
    """The contribution from the change in the segment's return rate."""
    cohort_mix: float
    """The contribution from the change in the segment's share of eligible units."""
    value: str | Unset = UNSET
    """The literal entry-event property value for a value row."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        current = self.current.to_dict()

        previous = self.previous.to_dict()

        contribution = self.contribution

        within_segment = self.within_segment

        cohort_mix = self.cohort_mix

        value = self.value

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "current": current,
                "previous": previous,
                "contribution": contribution,
                "within_segment": within_segment,
                "cohort_mix": cohort_mix,
            }
        )
        if value is not UNSET:
            field_dict["value"] = value

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.retention_alert_segment_counts import RetentionAlertSegmentCounts

        d = dict(src_dict)
        kind = check_retention_alert_segment_kind(d.pop("kind"))

        current = RetentionAlertSegmentCounts.from_dict(d.pop("current"))

        previous = RetentionAlertSegmentCounts.from_dict(d.pop("previous"))

        contribution = d.pop("contribution")

        within_segment = d.pop("within_segment")

        cohort_mix = d.pop("cohort_mix")

        value = d.pop("value", UNSET)

        retention_alert_segment = cls(
            kind=kind,
            current=current,
            previous=previous,
            contribution=contribution,
            within_segment=within_segment,
            cohort_mix=cohort_mix,
            value=value,
        )

        retention_alert_segment.additional_properties = d
        return retention_alert_segment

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
