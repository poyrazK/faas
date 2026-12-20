from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.database_restore_switch_preview_status import (
    DatabaseRestoreSwitchPreviewStatus,
    check_database_restore_switch_preview_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_restore_switch_binding import DatabaseRestoreSwitchBinding
    from ..models.database_restore_switch_capacity import DatabaseRestoreSwitchCapacity
    from ..models.database_restore_switch_rehearsal import DatabaseRestoreSwitchRehearsal
    from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness
    from ..models.release_database_ref import ReleaseDatabaseRef


T = TypeVar("T", bound="DatabaseRestoreSwitchPreview")


@_attrs_define
class DatabaseRestoreSwitchPreview:
    """Proposed PostgreSQL restore and app switch based on current metadata. No resources are reserved."""

    app: str
    app_id: UUID
    scope: str
    source_database: ReleaseDatabaseRef
    """A managed PostgreSQL database a release command can migrate."""
    target_name: str
    point_in_time: datetime.datetime
    status: DatabaseRestoreSwitchPreviewStatus
    code: str
    detail: str
    bindings: list[DatabaseRestoreSwitchBinding]
    other_app_count: int
    """Other apps with bindings that stay on the source."""
    other_scope_binding_count: int
    """Bindings of the selected app in other scopes that stay on the source."""
    downtime: str
    post_restore_writes: str
    serving_deployment_id: UUID | Unset = UNSET
    restore_readiness: ManagedPostgresRestoreReadiness | Unset = UNSET
    """Evidence about restore bounds from the single-database metadata read. Provider retention settings establish
    a time limit. Recovering data at a given point is verified by restoring a copy."""
    other_app_names: list[str] | Unset = UNSET
    """Names of other apps the caller can read."""
    database_capacity: DatabaseRestoreSwitchCapacity | Unset = UNSET
    """Database capacity observation associated with a PostgreSQL restore switch preview."""
    plan_hash: str | Unset = UNSET
    """Review hash to pass back when applying the same switch."""
    plan_expires_at: datetime.datetime | Unset = UNSET
    next_action: str | Unset = UNSET
    rehearsal: DatabaseRestoreSwitchRehearsal | Unset = UNSET
    """Completed app rehearsal evidence attached to a reviewed PostgreSQL restore switch."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        scope = self.scope

        source_database = self.source_database.to_dict()

        target_name = self.target_name

        point_in_time = self.point_in_time.isoformat()

        status: str = self.status

        code = self.code

        detail = self.detail

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        other_app_count = self.other_app_count

        other_scope_binding_count = self.other_scope_binding_count

        downtime = self.downtime

        post_restore_writes = self.post_restore_writes

        serving_deployment_id: str | Unset = UNSET
        if not isinstance(self.serving_deployment_id, Unset):
            serving_deployment_id = str(self.serving_deployment_id)

        restore_readiness: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restore_readiness, Unset):
            restore_readiness = self.restore_readiness.to_dict()

        other_app_names: list[str] | Unset = UNSET
        if not isinstance(self.other_app_names, Unset):
            other_app_names = self.other_app_names

        database_capacity: dict[str, Any] | Unset = UNSET
        if not isinstance(self.database_capacity, Unset):
            database_capacity = self.database_capacity.to_dict()

        plan_hash = self.plan_hash

        plan_expires_at: str | Unset = UNSET
        if not isinstance(self.plan_expires_at, Unset):
            plan_expires_at = self.plan_expires_at.isoformat()

        next_action = self.next_action

        rehearsal: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rehearsal, Unset):
            rehearsal = self.rehearsal.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "scope": scope,
                "source_database": source_database,
                "target_name": target_name,
                "point_in_time": point_in_time,
                "status": status,
                "code": code,
                "detail": detail,
                "bindings": bindings,
                "other_app_count": other_app_count,
                "other_scope_binding_count": other_scope_binding_count,
                "downtime": downtime,
                "post_restore_writes": post_restore_writes,
            }
        )
        if serving_deployment_id is not UNSET:
            field_dict["serving_deployment_id"] = serving_deployment_id
        if restore_readiness is not UNSET:
            field_dict["restore_readiness"] = restore_readiness
        if other_app_names is not UNSET:
            field_dict["other_app_names"] = other_app_names
        if database_capacity is not UNSET:
            field_dict["database_capacity"] = database_capacity
        if plan_hash is not UNSET:
            field_dict["plan_hash"] = plan_hash
        if plan_expires_at is not UNSET:
            field_dict["plan_expires_at"] = plan_expires_at
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if rehearsal is not UNSET:
            field_dict["rehearsal"] = rehearsal

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_restore_switch_binding import DatabaseRestoreSwitchBinding
        from ..models.database_restore_switch_capacity import DatabaseRestoreSwitchCapacity
        from ..models.database_restore_switch_rehearsal import DatabaseRestoreSwitchRehearsal
        from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness
        from ..models.release_database_ref import ReleaseDatabaseRef

        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        source_database = ReleaseDatabaseRef.from_dict(d.pop("source_database"))

        target_name = d.pop("target_name")

        point_in_time = datetime.datetime.fromisoformat(d.pop("point_in_time"))

        status = check_database_restore_switch_preview_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = DatabaseRestoreSwitchBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        other_app_count = d.pop("other_app_count")

        other_scope_binding_count = d.pop("other_scope_binding_count")

        downtime = d.pop("downtime")

        post_restore_writes = d.pop("post_restore_writes")

        _serving_deployment_id = d.pop("serving_deployment_id", UNSET)
        serving_deployment_id: UUID | Unset
        if isinstance(_serving_deployment_id, Unset):
            serving_deployment_id = UNSET
        else:
            serving_deployment_id = UUID(_serving_deployment_id)

        _restore_readiness = d.pop("restore_readiness", UNSET)
        restore_readiness: ManagedPostgresRestoreReadiness | Unset
        if isinstance(_restore_readiness, Unset):
            restore_readiness = UNSET
        else:
            restore_readiness = ManagedPostgresRestoreReadiness.from_dict(_restore_readiness)

        other_app_names = cast(list[str], d.pop("other_app_names", UNSET))

        _database_capacity = d.pop("database_capacity", UNSET)
        database_capacity: DatabaseRestoreSwitchCapacity | Unset
        if isinstance(_database_capacity, Unset):
            database_capacity = UNSET
        else:
            database_capacity = DatabaseRestoreSwitchCapacity.from_dict(_database_capacity)

        plan_hash = d.pop("plan_hash", UNSET)

        _plan_expires_at = d.pop("plan_expires_at", UNSET)
        plan_expires_at: datetime.datetime | Unset
        if isinstance(_plan_expires_at, Unset):
            plan_expires_at = UNSET
        else:
            plan_expires_at = datetime.datetime.fromisoformat(_plan_expires_at)

        next_action = d.pop("next_action", UNSET)

        _rehearsal = d.pop("rehearsal", UNSET)
        rehearsal: DatabaseRestoreSwitchRehearsal | Unset
        if isinstance(_rehearsal, Unset):
            rehearsal = UNSET
        else:
            rehearsal = DatabaseRestoreSwitchRehearsal.from_dict(_rehearsal)

        database_restore_switch_preview = cls(
            app=app,
            app_id=app_id,
            scope=scope,
            source_database=source_database,
            target_name=target_name,
            point_in_time=point_in_time,
            status=status,
            code=code,
            detail=detail,
            bindings=bindings,
            other_app_count=other_app_count,
            other_scope_binding_count=other_scope_binding_count,
            downtime=downtime,
            post_restore_writes=post_restore_writes,
            serving_deployment_id=serving_deployment_id,
            restore_readiness=restore_readiness,
            other_app_names=other_app_names,
            database_capacity=database_capacity,
            plan_hash=plan_hash,
            plan_expires_at=plan_expires_at,
            next_action=next_action,
            rehearsal=rehearsal,
        )

        database_restore_switch_preview.additional_properties = d
        return database_restore_switch_preview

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
