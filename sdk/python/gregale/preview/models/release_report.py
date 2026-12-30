from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_report_app import ReleaseReportApp
    from ..models.release_report_period import ReleaseReportPeriod


T = TypeVar("T", bound="ReleaseReport")


@_attrs_define
class ReleaseReport:
    """How often production releases go out, how many failed and how fast they were taken back."""

    days: int
    from_: datetime.datetime
    until: datetime.datetime
    current: ReleaseReportPeriod
    """Releases that first took production traffic in a period."""
    previous: ReleaseReportPeriod
    """Releases that first took production traffic in a period."""
    apps: list[ReleaseReportApp]
    """Apps that released in either period, busiest first."""
    app: str | Unset = UNSET
    """Set when the report covers one app."""
    truncated: bool | Unset = UNSET
    """The oldest releases are missing because the account released more than one report reads."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        days = self.days

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        current = self.current.to_dict()

        previous = self.previous.to_dict()

        apps = []
        for apps_item_data in self.apps:
            apps_item = apps_item_data.to_dict()
            apps.append(apps_item)

        app = self.app

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "days": days,
                "from": from_,
                "until": until,
                "current": current,
                "previous": previous,
                "apps": apps,
            }
        )
        if app is not UNSET:
            field_dict["app"] = app
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_report_app import ReleaseReportApp
        from ..models.release_report_period import ReleaseReportPeriod

        d = dict(src_dict)
        days = d.pop("days")

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        current = ReleaseReportPeriod.from_dict(d.pop("current"))

        previous = ReleaseReportPeriod.from_dict(d.pop("previous"))

        apps = []
        _apps = d.pop("apps")
        for apps_item_data in _apps:
            apps_item = ReleaseReportApp.from_dict(apps_item_data)

            apps.append(apps_item)

        app = d.pop("app", UNSET)

        truncated = d.pop("truncated", UNSET)

        release_report = cls(
            days=days,
            from_=from_,
            until=until,
            current=current,
            previous=previous,
            apps=apps,
            app=app,
            truncated=truncated,
        )

        release_report.additional_properties = d
        return release_report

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
