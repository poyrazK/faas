from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_configuration_report_status import (
    PreviewConfigurationReportStatus,
    check_preview_configuration_report_status,
)

if TYPE_CHECKING:
    from ..models.source_configuration_check import SourceConfigurationCheck


T = TypeVar("T", bound="PreviewConfigurationReport")


@_attrs_define
class PreviewConfigurationReport:
    """Metadata-only configuration diagnosis for a single-app PR preview head."""

    commit_sha: str
    scope: str
    status: PreviewConfigurationReportStatus
    checks: list[SourceConfigurationCheck]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        commit_sha = self.commit_sha

        scope = self.scope

        status: str = self.status

        checks = []
        for checks_item_data in self.checks:
            checks_item = checks_item_data.to_dict()
            checks.append(checks_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "commit_sha": commit_sha,
                "scope": scope,
                "status": status,
                "checks": checks,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.source_configuration_check import SourceConfigurationCheck

        d = dict(src_dict)
        commit_sha = d.pop("commit_sha")

        scope = d.pop("scope")

        status = check_preview_configuration_report_status(d.pop("status"))

        checks = []
        _checks = d.pop("checks")
        for checks_item_data in _checks:
            checks_item = SourceConfigurationCheck.from_dict(checks_item_data)

            checks.append(checks_item)

        preview_configuration_report = cls(
            commit_sha=commit_sha,
            scope=scope,
            status=status,
            checks=checks,
        )

        preview_configuration_report.additional_properties = d
        return preview_configuration_report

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
