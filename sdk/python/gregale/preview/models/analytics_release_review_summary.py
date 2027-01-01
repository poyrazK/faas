from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.analytics_release_review_summary_kind import (
    AnalyticsReleaseReviewSummaryKind,
    check_analytics_release_review_summary_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AnalyticsReleaseReviewSummary")


@_attrs_define
class AnalyticsReleaseReviewSummary:
    """Analytics release review summary."""

    id: UUID
    flag: str
    config_version: int
    report_name: str
    created_at: datetime.datetime
    kind: AnalyticsReleaseReviewSummaryKind | Unset = UNSET
    """Older funnel reviews may omit the kind."""
    release_id: UUID | Unset = UNSET
    """Release ID for a saved release comparison."""
    app: str | Unset = UNSET
    """App slug for a saved deploy comparison."""
    change_id: UUID | Unset = UNSET
    """Deploy ID from the deployment-changes list for a saved deploy comparison."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        flag = self.flag

        config_version = self.config_version

        report_name = self.report_name

        created_at = self.created_at.isoformat()

        kind: str | Unset = UNSET
        if not isinstance(self.kind, Unset):
            kind = self.kind

        release_id: str | Unset = UNSET
        if not isinstance(self.release_id, Unset):
            release_id = str(self.release_id)

        app = self.app

        change_id: str | Unset = UNSET
        if not isinstance(self.change_id, Unset):
            change_id = str(self.change_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "flag": flag,
                "config_version": config_version,
                "report_name": report_name,
                "created_at": created_at,
            }
        )
        if kind is not UNSET:
            field_dict["kind"] = kind
        if release_id is not UNSET:
            field_dict["release_id"] = release_id
        if app is not UNSET:
            field_dict["app"] = app
        if change_id is not UNSET:
            field_dict["change_id"] = change_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        flag = d.pop("flag")

        config_version = d.pop("config_version")

        report_name = d.pop("report_name")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        _kind = d.pop("kind", UNSET)
        kind: AnalyticsReleaseReviewSummaryKind | Unset
        if isinstance(_kind, Unset):
            kind = UNSET
        else:
            kind = check_analytics_release_review_summary_kind(_kind)

        _release_id = d.pop("release_id", UNSET)
        release_id: UUID | Unset
        if isinstance(_release_id, Unset):
            release_id = UNSET
        else:
            release_id = UUID(_release_id)

        app = d.pop("app", UNSET)

        _change_id = d.pop("change_id", UNSET)
        change_id: UUID | Unset
        if isinstance(_change_id, Unset):
            change_id = UNSET
        else:
            change_id = UUID(_change_id)

        analytics_release_review_summary = cls(
            id=id,
            flag=flag,
            config_version=config_version,
            report_name=report_name,
            created_at=created_at,
            kind=kind,
            release_id=release_id,
            app=app,
            change_id=change_id,
        )

        analytics_release_review_summary.additional_properties = d
        return analytics_release_review_summary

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
