from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_alert_code import (
    ProjectEnvironmentBackupAlertCode,
    check_project_environment_backup_alert_code,
)
from ..models.project_environment_backup_alert_status import (
    ProjectEnvironmentBackupAlertStatus,
    check_project_environment_backup_alert_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_alert_database import ProjectEnvironmentBackupAlertDatabase
    from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp


T = TypeVar("T", bound="ProjectEnvironmentBackupAlert")


@_attrs_define
class ProjectEnvironmentBackupAlert:
    """The current policy or timing concern for an environment's portable backups."""

    status: ProjectEnvironmentBackupAlertStatus
    code: ProjectEnvironmentBackupAlertCode
    policy_revision: int
    warn_before_seconds: int
    databases: list[ProjectEnvironmentBackupAlertDatabase]
    follow_up: ProjectEnvironmentBackupFollowUp | Unset = UNSET
    """A follow-up command or tool grounded in the reviewed backup results."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code: str = self.code

        policy_revision = self.policy_revision

        warn_before_seconds = self.warn_before_seconds

        databases = []
        for databases_item_data in self.databases:
            databases_item = databases_item_data.to_dict()
            databases.append(databases_item)

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "policy_revision": policy_revision,
                "warn_before_seconds": warn_before_seconds,
                "databases": databases,
            }
        )
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_alert_database import ProjectEnvironmentBackupAlertDatabase
        from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp

        d = dict(src_dict)
        status = check_project_environment_backup_alert_status(d.pop("status"))

        code = check_project_environment_backup_alert_code(d.pop("code"))

        policy_revision = d.pop("policy_revision")

        warn_before_seconds = d.pop("warn_before_seconds")

        databases = []
        _databases = d.pop("databases")
        for databases_item_data in _databases:
            databases_item = ProjectEnvironmentBackupAlertDatabase.from_dict(databases_item_data)

            databases.append(databases_item)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: ProjectEnvironmentBackupFollowUp | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = ProjectEnvironmentBackupFollowUp.from_dict(_follow_up)

        project_environment_backup_alert = cls(
            status=status,
            code=code,
            policy_revision=policy_revision,
            warn_before_seconds=warn_before_seconds,
            databases=databases,
            follow_up=follow_up,
        )

        project_environment_backup_alert.additional_properties = d
        return project_environment_backup_alert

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
