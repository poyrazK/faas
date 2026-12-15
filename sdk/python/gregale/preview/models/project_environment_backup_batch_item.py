from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_refresh_status import ProjectEnvironmentBackupRefreshStatus


T = TypeVar("T", bound="ProjectEnvironmentBackupBatchItem")


@_attrs_define
class ProjectEnvironmentBackupBatchItem:
    """The current operation or satisfying verification for one database in the batch."""

    database_id: UUID
    operation_id: UUID
    refresh: ProjectEnvironmentBackupRefreshStatus | Unset = UNSET
    """The environment's latest refresh status for a dependent PostgreSQL database."""
    satisfied_by_verification_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        operation_id = str(self.operation_id)

        refresh: dict[str, Any] | Unset = UNSET
        if not isinstance(self.refresh, Unset):
            refresh = self.refresh.to_dict()

        satisfied_by_verification_id: str | Unset = UNSET
        if not isinstance(self.satisfied_by_verification_id, Unset):
            satisfied_by_verification_id = str(self.satisfied_by_verification_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "operation_id": operation_id,
            }
        )
        if refresh is not UNSET:
            field_dict["refresh"] = refresh
        if satisfied_by_verification_id is not UNSET:
            field_dict["satisfied_by_verification_id"] = satisfied_by_verification_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_refresh_status import ProjectEnvironmentBackupRefreshStatus

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        operation_id = UUID(d.pop("operation_id"))

        _refresh = d.pop("refresh", UNSET)
        refresh: ProjectEnvironmentBackupRefreshStatus | Unset
        if isinstance(_refresh, Unset):
            refresh = UNSET
        else:
            refresh = ProjectEnvironmentBackupRefreshStatus.from_dict(_refresh)

        _satisfied_by_verification_id = d.pop("satisfied_by_verification_id", UNSET)
        satisfied_by_verification_id: UUID | Unset
        if isinstance(_satisfied_by_verification_id, Unset):
            satisfied_by_verification_id = UNSET
        else:
            satisfied_by_verification_id = UUID(_satisfied_by_verification_id)

        project_environment_backup_batch_item = cls(
            database_id=database_id,
            operation_id=operation_id,
            refresh=refresh,
            satisfied_by_verification_id=satisfied_by_verification_id,
        )

        project_environment_backup_batch_item.additional_properties = d
        return project_environment_backup_batch_item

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
