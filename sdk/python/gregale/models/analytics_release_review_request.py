from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.analytics_release_review_request_kind import (
    AnalyticsReleaseReviewRequestKind,
    check_analytics_release_review_request_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AnalyticsReleaseReviewRequest")


@_attrs_define
class AnalyticsReleaseReviewRequest:
    """Analytics release review request."""

    flag: str
    config_version: int
    report_key: str
    kind: AnalyticsReleaseReviewRequestKind | Unset = UNSET
    """Defaults to funnel when omitted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        flag = self.flag

        config_version = self.config_version

        report_key = self.report_key

        kind: str | Unset = UNSET
        if not isinstance(self.kind, Unset):
            kind = self.kind

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "flag": flag,
                "config_version": config_version,
                "report_key": report_key,
            }
        )
        if kind is not UNSET:
            field_dict["kind"] = kind

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        flag = d.pop("flag")

        config_version = d.pop("config_version")

        report_key = d.pop("report_key")

        _kind = d.pop("kind", UNSET)
        kind: AnalyticsReleaseReviewRequestKind | Unset
        if isinstance(_kind, Unset):
            kind = UNSET
        else:
            kind = check_analytics_release_review_request_kind(_kind)

        analytics_release_review_request = cls(
            flag=flag,
            config_version=config_version,
            report_key=report_key,
            kind=kind,
        )

        analytics_release_review_request.additional_properties = d
        return analytics_release_review_request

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
