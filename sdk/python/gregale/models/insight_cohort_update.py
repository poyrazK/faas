from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="InsightCohortUpdate")


@_attrs_define
class InsightCohortUpdate:
    """Settings to change on a saved cohort."""

    events: bool
    """Turn membership events on or off. Turning them on takes the current members as the baseline."""

    def to_dict(self) -> dict[str, Any]:
        events = self.events

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "events": events,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        events = d.pop("events")

        insight_cohort_update = cls(
            events=events,
        )

        return insight_cohort_update
