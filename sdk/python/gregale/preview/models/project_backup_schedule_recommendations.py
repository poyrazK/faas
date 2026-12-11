from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_backup_schedule_recommendations_status import (
    ProjectBackupScheduleRecommendationsStatus,
    check_project_backup_schedule_recommendations_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_backup_schedule_candidate import ProjectBackupScheduleCandidate
    from ..models.project_backup_schedule_impact import ProjectBackupScheduleImpact


T = TypeVar("T", bound="ProjectBackupScheduleRecommendations")


@_attrs_define
class ProjectBackupScheduleRecommendations:
    """Candidate daily start times ranked by their projected verification headroom."""

    window_utc: str
    minimum_headroom_seconds: int
    status: ProjectBackupScheduleRecommendationsStatus
    impact: ProjectBackupScheduleImpact
    """The current and proposed delivery timing against protected environment deadlines."""
    candidates: list[ProjectBackupScheduleCandidate]
    recommended_daily_at_utc: str | Unset = UNSET
    """Highest ranked candidate that satisfies the headroom and evidence requirements."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window_utc = self.window_utc

        minimum_headroom_seconds = self.minimum_headroom_seconds

        status: str = self.status

        impact = self.impact.to_dict()

        candidates = []
        for candidates_item_data in self.candidates:
            candidates_item = candidates_item_data.to_dict()
            candidates.append(candidates_item)

        recommended_daily_at_utc = self.recommended_daily_at_utc

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window_utc": window_utc,
                "minimum_headroom_seconds": minimum_headroom_seconds,
                "status": status,
                "impact": impact,
                "candidates": candidates,
            }
        )
        if recommended_daily_at_utc is not UNSET:
            field_dict["recommended_daily_at_utc"] = recommended_daily_at_utc

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_backup_schedule_candidate import ProjectBackupScheduleCandidate
        from ..models.project_backup_schedule_impact import ProjectBackupScheduleImpact

        d = dict(src_dict)
        window_utc = d.pop("window_utc")

        minimum_headroom_seconds = d.pop("minimum_headroom_seconds")

        status = check_project_backup_schedule_recommendations_status(d.pop("status"))

        impact = ProjectBackupScheduleImpact.from_dict(d.pop("impact"))

        candidates = []
        _candidates = d.pop("candidates")
        for candidates_item_data in _candidates:
            candidates_item = ProjectBackupScheduleCandidate.from_dict(candidates_item_data)

            candidates.append(candidates_item)

        recommended_daily_at_utc = d.pop("recommended_daily_at_utc", UNSET)

        project_backup_schedule_recommendations = cls(
            window_utc=window_utc,
            minimum_headroom_seconds=minimum_headroom_seconds,
            status=status,
            impact=impact,
            candidates=candidates,
            recommended_daily_at_utc=recommended_daily_at_utc,
        )

        project_backup_schedule_recommendations.additional_properties = d
        return project_backup_schedule_recommendations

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
