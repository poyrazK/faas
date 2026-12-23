from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="InsightTrendCohort")


@_attrs_define
class InsightTrendCohort:
    """Materialized live cohort membership used by the report."""

    key: str
    members: int
    truncated: bool
    refreshed_at: datetime.datetime

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        members = self.members

        truncated = self.truncated

        refreshed_at = self.refreshed_at.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "key": key,
                "members": members,
                "truncated": truncated,
                "refreshed_at": refreshed_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        members = d.pop("members")

        truncated = d.pop("truncated")

        refreshed_at = datetime.datetime.fromisoformat(d.pop("refreshed_at"))

        insight_trend_cohort = cls(
            key=key,
            members=members,
            truncated=truncated,
            refreshed_at=refreshed_at,
        )

        return insight_trend_cohort
