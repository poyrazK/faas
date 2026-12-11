from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_database_ref import ReleaseDatabaseRef
    from ..models.rollback_crossed_release import RollbackCrossedRelease


T = TypeVar("T", bound="RollbackDatabaseRestorePreview")


@_attrs_define
class RollbackDatabaseRestorePreview:
    """Read-only restore plan for an exact rollback pair. Writes after the restore point remain in the original database."""

    current_deployment_id: UUID
    target_deployment_id: UUID
    source_database: ReleaseDatabaseRef
    """A managed PostgreSQL database a release command can migrate."""
    target_name: str
    """Suggested name for the restored copy."""
    restore_point: datetime.datetime
    """UTC point in time used for the copy."""
    undone_releases: list[RollbackCrossedRelease]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        current_deployment_id = str(self.current_deployment_id)

        target_deployment_id = str(self.target_deployment_id)

        source_database = self.source_database.to_dict()

        target_name = self.target_name

        restore_point = self.restore_point.isoformat()

        undone_releases = []
        for undone_releases_item_data in self.undone_releases:
            undone_releases_item = undone_releases_item_data.to_dict()
            undone_releases.append(undone_releases_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "current_deployment_id": current_deployment_id,
                "target_deployment_id": target_deployment_id,
                "source_database": source_database,
                "target_name": target_name,
                "restore_point": restore_point,
                "undone_releases": undone_releases,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_database_ref import ReleaseDatabaseRef
        from ..models.rollback_crossed_release import RollbackCrossedRelease

        d = dict(src_dict)
        current_deployment_id = UUID(d.pop("current_deployment_id"))

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        source_database = ReleaseDatabaseRef.from_dict(d.pop("source_database"))

        target_name = d.pop("target_name")

        restore_point = datetime.datetime.fromisoformat(d.pop("restore_point"))

        undone_releases = []
        _undone_releases = d.pop("undone_releases")
        for undone_releases_item_data in _undone_releases:
            undone_releases_item = RollbackCrossedRelease.from_dict(undone_releases_item_data)

            undone_releases.append(undone_releases_item)

        rollback_database_restore_preview = cls(
            current_deployment_id=current_deployment_id,
            target_deployment_id=target_deployment_id,
            source_database=source_database,
            target_name=target_name,
            restore_point=restore_point,
            undone_releases=undone_releases,
        )

        rollback_database_restore_preview.additional_properties = d
        return rollback_database_restore_preview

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
