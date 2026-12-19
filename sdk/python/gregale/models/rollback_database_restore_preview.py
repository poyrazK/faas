from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness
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
    restore_plan_hash: str | Unset = UNSET
    """Pass this hash as restore_plan_hash when confirming this restore."""
    reused_database_id: UUID | Unset = UNSET
    """Ready permanent copy to reuse instead of creating a database."""
    restore_readiness: ManagedPostgresRestoreReadiness | Unset = UNSET
    """Evidence about restore bounds from the single-database metadata read. Provider retention settings establish
    a time limit. Recovering data at a given point is verified by restoring a copy."""
    databases_used: int | Unset = UNSET
    """Databases counted against the plan when checking a new copy."""
    database_limit: int | Unset = UNSET
    """Permanent database limit when checking a new copy."""
    capacity_mode: str | Unset = UNSET
    """Approval reserves a plan slot (plan), admits one extra copy (replacement) or pins an existing copy (reuse)."""
    source_grace_seconds: int | Unset = UNSET
    """Plan-limit grace for the original database after replacement."""
    latest_drill_status: str | Unset = UNSET
    """Latest recorded drill outcome for this source."""
    last_successful_drill_at: datetime.datetime | Unset = UNSET
    """Last successful drill check for this source."""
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

        restore_plan_hash = self.restore_plan_hash

        reused_database_id: str | Unset = UNSET
        if not isinstance(self.reused_database_id, Unset):
            reused_database_id = str(self.reused_database_id)

        restore_readiness: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restore_readiness, Unset):
            restore_readiness = self.restore_readiness.to_dict()

        databases_used = self.databases_used

        database_limit = self.database_limit

        capacity_mode = self.capacity_mode

        source_grace_seconds = self.source_grace_seconds

        latest_drill_status = self.latest_drill_status

        last_successful_drill_at: str | Unset = UNSET
        if not isinstance(self.last_successful_drill_at, Unset):
            last_successful_drill_at = self.last_successful_drill_at.isoformat()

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
        if restore_plan_hash is not UNSET:
            field_dict["restore_plan_hash"] = restore_plan_hash
        if reused_database_id is not UNSET:
            field_dict["reused_database_id"] = reused_database_id
        if restore_readiness is not UNSET:
            field_dict["restore_readiness"] = restore_readiness
        if databases_used is not UNSET:
            field_dict["databases_used"] = databases_used
        if database_limit is not UNSET:
            field_dict["database_limit"] = database_limit
        if capacity_mode is not UNSET:
            field_dict["capacity_mode"] = capacity_mode
        if source_grace_seconds is not UNSET:
            field_dict["source_grace_seconds"] = source_grace_seconds
        if latest_drill_status is not UNSET:
            field_dict["latest_drill_status"] = latest_drill_status
        if last_successful_drill_at is not UNSET:
            field_dict["last_successful_drill_at"] = last_successful_drill_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness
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

        restore_plan_hash = d.pop("restore_plan_hash", UNSET)

        _reused_database_id = d.pop("reused_database_id", UNSET)
        reused_database_id: UUID | Unset
        if isinstance(_reused_database_id, Unset):
            reused_database_id = UNSET
        else:
            reused_database_id = UUID(_reused_database_id)

        _restore_readiness = d.pop("restore_readiness", UNSET)
        restore_readiness: ManagedPostgresRestoreReadiness | Unset
        if isinstance(_restore_readiness, Unset):
            restore_readiness = UNSET
        else:
            restore_readiness = ManagedPostgresRestoreReadiness.from_dict(_restore_readiness)

        databases_used = d.pop("databases_used", UNSET)

        database_limit = d.pop("database_limit", UNSET)

        capacity_mode = d.pop("capacity_mode", UNSET)

        source_grace_seconds = d.pop("source_grace_seconds", UNSET)

        latest_drill_status = d.pop("latest_drill_status", UNSET)

        _last_successful_drill_at = d.pop("last_successful_drill_at", UNSET)
        last_successful_drill_at: datetime.datetime | Unset
        if isinstance(_last_successful_drill_at, Unset):
            last_successful_drill_at = UNSET
        else:
            last_successful_drill_at = datetime.datetime.fromisoformat(_last_successful_drill_at)

        rollback_database_restore_preview = cls(
            current_deployment_id=current_deployment_id,
            target_deployment_id=target_deployment_id,
            source_database=source_database,
            target_name=target_name,
            restore_point=restore_point,
            undone_releases=undone_releases,
            restore_plan_hash=restore_plan_hash,
            reused_database_id=reused_database_id,
            restore_readiness=restore_readiness,
            databases_used=databases_used,
            database_limit=database_limit,
            capacity_mode=capacity_mode,
            source_grace_seconds=source_grace_seconds,
            latest_drill_status=latest_drill_status,
            last_successful_drill_at=last_successful_drill_at,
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
