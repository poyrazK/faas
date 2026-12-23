from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_request import InsightFunnelRequest


T = TypeVar("T", bound="InsightDropOffCohortSource")


@_attrs_define
class InsightDropOffCohortSource:
    """Insight drop off cohort source."""

    funnel: InsightFunnelRequest
    """A funnel query."""
    step: int
    """One-based step with a following funnel step."""
    event: str
    """An empty string identifies no subsequent event. '(other)' identifies the grouped remainder."""
    funnel_name: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        funnel = self.funnel.to_dict()

        step = self.step

        event = self.event

        funnel_name = self.funnel_name

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "funnel": funnel,
                "step": step,
                "event": event,
            }
        )
        if funnel_name is not UNSET:
            field_dict["funnel_name"] = funnel_name

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_request import InsightFunnelRequest

        d = dict(src_dict)
        funnel = InsightFunnelRequest.from_dict(d.pop("funnel"))

        step = d.pop("step")

        event = d.pop("event")

        funnel_name = d.pop("funnel_name", UNSET)

        insight_drop_off_cohort_source = cls(
            funnel=funnel,
            step=step,
            event=event,
            funnel_name=funnel_name,
        )

        insight_drop_off_cohort_source.additional_properties = d
        return insight_drop_off_cohort_source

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
