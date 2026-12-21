from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.retention_alert_segment import RetentionAlertSegment


T = TypeVar("T", bound="RetentionAlertSegments")


@_attrs_define
class RetentionAlertSegments:
    """Entry-event property breakdown saved at the time of the breach. Positive effects add to the overall drop."""

    property_: str
    within_segment: float
    """Fraction of overall retention lost from changes in return rates within segments."""
    cohort_mix: float
    """Fraction of overall retention lost from changes in the share of eligible units in each segment."""
    rows: list[RetentionAlertSegment]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        property_ = self.property_

        within_segment = self.within_segment

        cohort_mix = self.cohort_mix

        rows = []
        for rows_item_data in self.rows:
            rows_item = rows_item_data.to_dict()
            rows.append(rows_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "property": property_,
                "within_segment": within_segment,
                "cohort_mix": cohort_mix,
                "rows": rows,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.retention_alert_segment import RetentionAlertSegment

        d = dict(src_dict)
        property_ = d.pop("property")

        within_segment = d.pop("within_segment")

        cohort_mix = d.pop("cohort_mix")

        rows = []
        _rows = d.pop("rows")
        for rows_item_data in _rows:
            rows_item = RetentionAlertSegment.from_dict(rows_item_data)

            rows.append(rows_item)

        retention_alert_segments = cls(
            property_=property_,
            within_segment=within_segment,
            cohort_mix=cohort_mix,
            rows=rows,
        )

        retention_alert_segments.additional_properties = d
        return retention_alert_segments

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
