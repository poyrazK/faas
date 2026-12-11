from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_refresh_status_state import (
    ProjectEnvironmentBackupRefreshStatusState,
    check_project_environment_backup_refresh_status_state,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectEnvironmentBackupRefreshStatus")


@_attrs_define
class ProjectEnvironmentBackupRefreshStatus:
    """The environment's latest refresh status for a dependent PostgreSQL database."""

    operation_id: UUID
    state: ProjectEnvironmentBackupRefreshStatusState
    archive_id: UUID | Unset = UNSET
    error_code: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = str(self.operation_id)

        state: str = self.state

        archive_id: str | Unset = UNSET
        if not isinstance(self.archive_id, Unset):
            archive_id = str(self.archive_id)

        error_code = self.error_code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
                "state": state,
            }
        )
        if archive_id is not UNSET:
            field_dict["archive_id"] = archive_id
        if error_code is not UNSET:
            field_dict["error_code"] = error_code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        operation_id = UUID(d.pop("operation_id"))

        state = check_project_environment_backup_refresh_status_state(d.pop("state"))

        _archive_id = d.pop("archive_id", UNSET)
        archive_id: UUID | Unset
        if isinstance(_archive_id, Unset):
            archive_id = UNSET
        else:
            archive_id = UUID(_archive_id)

        error_code = d.pop("error_code", UNSET)

        project_environment_backup_refresh_status = cls(
            operation_id=operation_id,
            state=state,
            archive_id=archive_id,
            error_code=error_code,
        )

        project_environment_backup_refresh_status.additional_properties = d
        return project_environment_backup_refresh_status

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
