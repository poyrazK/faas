from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.source_configuration_preflight_status import (
    SourceConfigurationPreflightStatus,
    check_source_configuration_preflight_status,
)

if TYPE_CHECKING:
    from ..models.source_configuration_check import SourceConfigurationCheck


T = TypeVar("T", bound="SourceConfigurationPreflight")


@_attrs_define
class SourceConfigurationPreflight:
    """Metadata-only configuration checks for the exact production source and app."""

    app_id: UUID
    app: str
    scope: str
    commit_sha: str
    status: SourceConfigurationPreflightStatus
    checks: list[SourceConfigurationCheck]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = str(self.app_id)

        app = self.app

        scope = self.scope

        commit_sha = self.commit_sha

        status: str = self.status

        checks = []
        for checks_item_data in self.checks:
            checks_item = checks_item_data.to_dict()
            checks.append(checks_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app": app,
                "scope": scope,
                "commit_sha": commit_sha,
                "status": status,
                "checks": checks,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.source_configuration_check import SourceConfigurationCheck

        d = dict(src_dict)
        app_id = UUID(d.pop("app_id"))

        app = d.pop("app")

        scope = d.pop("scope")

        commit_sha = d.pop("commit_sha")

        status = check_source_configuration_preflight_status(d.pop("status"))

        checks = []
        _checks = d.pop("checks")
        for checks_item_data in _checks:
            checks_item = SourceConfigurationCheck.from_dict(checks_item_data)

            checks.append(checks_item)

        source_configuration_preflight = cls(
            app_id=app_id,
            app=app,
            scope=scope,
            commit_sha=commit_sha,
            status=status,
            checks=checks,
        )

        source_configuration_preflight.additional_properties = d
        return source_configuration_preflight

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
