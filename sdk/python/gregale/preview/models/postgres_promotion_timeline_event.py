from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_timeline_event_phase import (
    PostgresPromotionTimelineEventPhase,
    check_postgres_promotion_timeline_event_phase,
)
from ..models.postgres_promotion_timeline_event_source import (
    PostgresPromotionTimelineEventSource,
    check_postgres_promotion_timeline_event_source,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresPromotionTimelineEvent")


@_attrs_define
class PostgresPromotionTimelineEvent:
    """A release transition or observation boundary recorded for the timeline."""

    at: datetime.datetime
    kind: str
    source: PostgresPromotionTimelineEventSource
    phase: PostgresPromotionTimelineEventPhase
    likely_cause: str | Unset = UNSET
    """Inferred compute-start trigger from activity history."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        at = self.at.isoformat()

        kind = self.kind

        source: str = self.source

        phase: str = self.phase

        likely_cause = self.likely_cause

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "at": at,
                "kind": kind,
                "source": source,
                "phase": phase,
            }
        )
        if likely_cause is not UNSET:
            field_dict["likely_cause"] = likely_cause

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        at = datetime.datetime.fromisoformat(d.pop("at"))

        kind = d.pop("kind")

        source = check_postgres_promotion_timeline_event_source(d.pop("source"))

        phase = check_postgres_promotion_timeline_event_phase(d.pop("phase"))

        likely_cause = d.pop("likely_cause", UNSET)

        postgres_promotion_timeline_event = cls(
            at=at,
            kind=kind,
            source=source,
            phase=phase,
            likely_cause=likely_cause,
        )

        postgres_promotion_timeline_event.additional_properties = d
        return postgres_promotion_timeline_event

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
