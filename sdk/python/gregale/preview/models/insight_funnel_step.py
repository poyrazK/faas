from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_step_timing import InsightFunnelStepTiming


T = TypeVar("T", bound="InsightFunnelStep")


@_attrs_define
class InsightFunnelStep:
    """Units and conversion of one funnel step."""

    event: str
    units: int
    conversion_from_first: float
    conversion_from_previous: float
    timing: InsightFunnelStepTiming | Unset = UNSET
    """Elapsed time from the preceding matched step among units that completed both steps."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        units = self.units

        conversion_from_first = self.conversion_from_first

        conversion_from_previous = self.conversion_from_previous

        timing: dict[str, Any] | Unset = UNSET
        if not isinstance(self.timing, Unset):
            timing = self.timing.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event": event,
                "units": units,
                "conversion_from_first": conversion_from_first,
                "conversion_from_previous": conversion_from_previous,
            }
        )
        if timing is not UNSET:
            field_dict["timing"] = timing

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_step_timing import InsightFunnelStepTiming

        d = dict(src_dict)
        event = d.pop("event")

        units = d.pop("units")

        conversion_from_first = d.pop("conversion_from_first")

        conversion_from_previous = d.pop("conversion_from_previous")

        _timing = d.pop("timing", UNSET)
        timing: InsightFunnelStepTiming | Unset
        if isinstance(_timing, Unset):
            timing = UNSET
        else:
            timing = InsightFunnelStepTiming.from_dict(_timing)

        insight_funnel_step = cls(
            event=event,
            units=units,
            conversion_from_first=conversion_from_first,
            conversion_from_previous=conversion_from_previous,
            timing=timing,
        )

        insight_funnel_step.additional_properties = d
        return insight_funnel_step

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
