from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_database_availability import (
    ManagedPostgresDatabaseAvailability,
    check_managed_postgres_database_availability,
)
from ..models.managed_postgres_database_hold import ManagedPostgresDatabaseHold, check_managed_postgres_database_hold
from ..models.managed_postgres_database_plan_excess import (
    ManagedPostgresDatabasePlanExcess,
    check_managed_postgres_database_plan_excess,
)
from ..models.managed_postgres_database_service_class import (
    ManagedPostgresDatabaseServiceClass,
    check_managed_postgres_database_service_class,
)
from ..models.managed_postgres_database_state import ManagedPostgresDatabaseState, check_managed_postgres_database_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_health import ManagedPostgresHealth
    from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun
    from ..models.managed_postgres_restore_range import ManagedPostgresRestoreRange
    from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness
    from ..models.managed_postgres_restore_verification import ManagedPostgresRestoreVerification


T = TypeVar("T", bound="ManagedPostgresDatabase")


@_attrs_define
class ManagedPostgresDatabase:
    """Managed PostgreSQL metadata. Provider IDs and credentials are never returned."""

    id: str
    name: str
    region: str
    postgres_major: int
    service_class: ManagedPostgresDatabaseServiceClass
    availability: ManagedPostgresDatabaseAvailability
    scale_to_zero: bool
    storage_limit_bytes: int
    restore_window_seconds: int
    """Configured point-in-time restore window in seconds."""
    state: ManagedPostgresDatabaseState
    created_at: datetime.datetime
    updated_at: datetime.datetime
    health: ManagedPostgresHealth | Unset = UNSET
    """Cached read-only provider observation, separate from lifecycle state. Healthy does not prove SQL
    connectivity. Failed checks update checked_at while retaining last_success_at; stale observations must not imply
    current availability."""
    suspend_timeout_seconds: int | Unset = UNSET
    """Seconds a scale-to-zero database stays up after its last activity; absent for an always-on database."""
    suspend_timeout_custom: bool | Unset = UNSET
    """True when the database has its own suspend timeout rather than the platform default."""
    wake_with_app: bool | Unset = UNSET
    """True when the database starts when an app bound to it wakes."""
    restore_source_database_id: None | str | Unset = UNSET
    restore_point_in_time: datetime.datetime | None | Unset = UNSET
    masked_branch: bool | Unset = UNSET
    """True for a branch created by a masked logical copy."""
    last_error_code: None | str | Unset = UNSET
    deleted_at: datetime.datetime | None | Unset = UNSET
    restorable_until: datetime.datetime | Unset = UNSET
    """Set while the database's delete is scheduled: it can be undeleted until then, and is purged after."""
    restore_slot_until: datetime.datetime | Unset = UNSET
    """Set while a restored database is one past the plan's database limit. It becomes an ordinary database once
    the account has room; otherwise its delete is scheduled at this time."""
    expires_at: datetime.datetime | Unset = UNSET
    """Set on a database restored with ttl_seconds. Its bindings are revoked and it is purged at this time."""
    plan_excess: ManagedPostgresDatabasePlanExcess | Unset = UNSET
    """Set while the plan no longer includes this database, for example after a subscription ended, and it is
    suspended: database_limit when it ranks past the plan's database limit (oldest databases are kept),
    service_class when the plan does not include its class. Its data is kept. Upgrading, deleting a database or
    resizing to an included class resumes it."""
    hold: ManagedPostgresDatabaseHold | Unset = UNSET
    """Set while the platform stops this database's compute and refuses its connections although its state is
    ready: compute_ceiling once the account used its monthly compute ceiling; egress once this database sent its own
    monthly egress allowance (500 GB); inactive while the account is suspended; plan_excess (see plan_excess);
    preview for a PR preview database once the account used 80% of its compute. Its data is kept. Omitted while
    nothing holds it; the platform applies a change within a few minutes."""
    restore_range: ManagedPostgresRestoreRange | Unset = UNSET
    """Retention-based time bounds for a restore from the source database."""
    restore_readiness: ManagedPostgresRestoreReadiness | Unset = UNSET
    """Evidence about restore bounds from the single-database metadata read. Provider retention settings establish
    a time limit. Recovering data at a given point is verified by restoring a copy."""
    latest_restore_verification: ManagedPostgresRestoreVerification | Unset = UNSET
    """Latest recorded provider lineage verification for a visible restore of the selected source's current data
    resource. Included in single-database reads. A verified result describes provider lineage. SQL checks are
    performed separately."""
    latest_restore_drill: ManagedPostgresRestoreDrillRun | Unset = UNSET
    """Recorded progress and outcome of one restore drill."""
    latest_restore_drill_attempt: ManagedPostgresRestoreDrillRun | Unset = UNSET
    """Recorded progress and outcome of one restore drill."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        name = self.name

        region = self.region

        postgres_major = self.postgres_major

        service_class: str = self.service_class

        availability: str = self.availability

        scale_to_zero = self.scale_to_zero

        storage_limit_bytes = self.storage_limit_bytes

        restore_window_seconds = self.restore_window_seconds

        state: str = self.state

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        health: dict[str, Any] | Unset = UNSET
        if not isinstance(self.health, Unset):
            health = self.health.to_dict()

        suspend_timeout_seconds = self.suspend_timeout_seconds

        suspend_timeout_custom = self.suspend_timeout_custom

        wake_with_app = self.wake_with_app

        restore_source_database_id: None | str | Unset
        if isinstance(self.restore_source_database_id, Unset):
            restore_source_database_id = UNSET
        else:
            restore_source_database_id = self.restore_source_database_id

        restore_point_in_time: None | str | Unset
        if isinstance(self.restore_point_in_time, Unset):
            restore_point_in_time = UNSET
        elif isinstance(self.restore_point_in_time, datetime.datetime):
            restore_point_in_time = self.restore_point_in_time.isoformat()
        else:
            restore_point_in_time = self.restore_point_in_time

        masked_branch = self.masked_branch

        last_error_code: None | str | Unset
        if isinstance(self.last_error_code, Unset):
            last_error_code = UNSET
        else:
            last_error_code = self.last_error_code

        deleted_at: None | str | Unset
        if isinstance(self.deleted_at, Unset):
            deleted_at = UNSET
        elif isinstance(self.deleted_at, datetime.datetime):
            deleted_at = self.deleted_at.isoformat()
        else:
            deleted_at = self.deleted_at

        restorable_until: str | Unset = UNSET
        if not isinstance(self.restorable_until, Unset):
            restorable_until = self.restorable_until.isoformat()

        restore_slot_until: str | Unset = UNSET
        if not isinstance(self.restore_slot_until, Unset):
            restore_slot_until = self.restore_slot_until.isoformat()

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        plan_excess: str | Unset = UNSET
        if not isinstance(self.plan_excess, Unset):
            plan_excess = self.plan_excess

        hold: str | Unset = UNSET
        if not isinstance(self.hold, Unset):
            hold = self.hold

        restore_range: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restore_range, Unset):
            restore_range = self.restore_range.to_dict()

        restore_readiness: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restore_readiness, Unset):
            restore_readiness = self.restore_readiness.to_dict()

        latest_restore_verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_restore_verification, Unset):
            latest_restore_verification = self.latest_restore_verification.to_dict()

        latest_restore_drill: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_restore_drill, Unset):
            latest_restore_drill = self.latest_restore_drill.to_dict()

        latest_restore_drill_attempt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_restore_drill_attempt, Unset):
            latest_restore_drill_attempt = self.latest_restore_drill_attempt.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "region": region,
                "postgres_major": postgres_major,
                "service_class": service_class,
                "availability": availability,
                "scale_to_zero": scale_to_zero,
                "storage_limit_bytes": storage_limit_bytes,
                "restore_window_seconds": restore_window_seconds,
                "state": state,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if health is not UNSET:
            field_dict["health"] = health
        if suspend_timeout_seconds is not UNSET:
            field_dict["suspend_timeout_seconds"] = suspend_timeout_seconds
        if suspend_timeout_custom is not UNSET:
            field_dict["suspend_timeout_custom"] = suspend_timeout_custom
        if wake_with_app is not UNSET:
            field_dict["wake_with_app"] = wake_with_app
        if restore_source_database_id is not UNSET:
            field_dict["restore_source_database_id"] = restore_source_database_id
        if restore_point_in_time is not UNSET:
            field_dict["restore_point_in_time"] = restore_point_in_time
        if masked_branch is not UNSET:
            field_dict["masked_branch"] = masked_branch
        if last_error_code is not UNSET:
            field_dict["last_error_code"] = last_error_code
        if deleted_at is not UNSET:
            field_dict["deleted_at"] = deleted_at
        if restorable_until is not UNSET:
            field_dict["restorable_until"] = restorable_until
        if restore_slot_until is not UNSET:
            field_dict["restore_slot_until"] = restore_slot_until
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at
        if plan_excess is not UNSET:
            field_dict["plan_excess"] = plan_excess
        if hold is not UNSET:
            field_dict["hold"] = hold
        if restore_range is not UNSET:
            field_dict["restore_range"] = restore_range
        if restore_readiness is not UNSET:
            field_dict["restore_readiness"] = restore_readiness
        if latest_restore_verification is not UNSET:
            field_dict["latest_restore_verification"] = latest_restore_verification
        if latest_restore_drill is not UNSET:
            field_dict["latest_restore_drill"] = latest_restore_drill
        if latest_restore_drill_attempt is not UNSET:
            field_dict["latest_restore_drill_attempt"] = latest_restore_drill_attempt

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_health import ManagedPostgresHealth
        from ..models.managed_postgres_restore_drill_run import ManagedPostgresRestoreDrillRun
        from ..models.managed_postgres_restore_range import ManagedPostgresRestoreRange
        from ..models.managed_postgres_restore_readiness import ManagedPostgresRestoreReadiness
        from ..models.managed_postgres_restore_verification import ManagedPostgresRestoreVerification

        d = dict(src_dict)
        id = d.pop("id")

        name = d.pop("name")

        region = d.pop("region")

        postgres_major = d.pop("postgres_major")

        service_class = check_managed_postgres_database_service_class(d.pop("service_class"))

        availability = check_managed_postgres_database_availability(d.pop("availability"))

        scale_to_zero = d.pop("scale_to_zero")

        storage_limit_bytes = d.pop("storage_limit_bytes")

        restore_window_seconds = d.pop("restore_window_seconds")

        state = check_managed_postgres_database_state(d.pop("state"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _health = d.pop("health", UNSET)
        health: ManagedPostgresHealth | Unset
        if isinstance(_health, Unset):
            health = UNSET
        else:
            health = ManagedPostgresHealth.from_dict(_health)

        suspend_timeout_seconds = d.pop("suspend_timeout_seconds", UNSET)

        suspend_timeout_custom = d.pop("suspend_timeout_custom", UNSET)

        wake_with_app = d.pop("wake_with_app", UNSET)

        def _parse_restore_source_database_id(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        restore_source_database_id = _parse_restore_source_database_id(d.pop("restore_source_database_id", UNSET))

        def _parse_restore_point_in_time(data: object) -> datetime.datetime | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, str):
                    raise TypeError()
                restore_point_in_time_type_0 = datetime.datetime.fromisoformat(data)

                return restore_point_in_time_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(datetime.datetime | None | Unset, data)

        restore_point_in_time = _parse_restore_point_in_time(d.pop("restore_point_in_time", UNSET))

        masked_branch = d.pop("masked_branch", UNSET)

        def _parse_last_error_code(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        last_error_code = _parse_last_error_code(d.pop("last_error_code", UNSET))

        def _parse_deleted_at(data: object) -> datetime.datetime | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, str):
                    raise TypeError()
                deleted_at_type_0 = datetime.datetime.fromisoformat(data)

                return deleted_at_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(datetime.datetime | None | Unset, data)

        deleted_at = _parse_deleted_at(d.pop("deleted_at", UNSET))

        _restorable_until = d.pop("restorable_until", UNSET)
        restorable_until: datetime.datetime | Unset
        if isinstance(_restorable_until, Unset):
            restorable_until = UNSET
        else:
            restorable_until = datetime.datetime.fromisoformat(_restorable_until)

        _restore_slot_until = d.pop("restore_slot_until", UNSET)
        restore_slot_until: datetime.datetime | Unset
        if isinstance(_restore_slot_until, Unset):
            restore_slot_until = UNSET
        else:
            restore_slot_until = datetime.datetime.fromisoformat(_restore_slot_until)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        _plan_excess = d.pop("plan_excess", UNSET)
        plan_excess: ManagedPostgresDatabasePlanExcess | Unset
        if isinstance(_plan_excess, Unset):
            plan_excess = UNSET
        else:
            plan_excess = check_managed_postgres_database_plan_excess(_plan_excess)

        _hold = d.pop("hold", UNSET)
        hold: ManagedPostgresDatabaseHold | Unset
        if isinstance(_hold, Unset):
            hold = UNSET
        else:
            hold = check_managed_postgres_database_hold(_hold)

        _restore_range = d.pop("restore_range", UNSET)
        restore_range: ManagedPostgresRestoreRange | Unset
        if isinstance(_restore_range, Unset):
            restore_range = UNSET
        else:
            restore_range = ManagedPostgresRestoreRange.from_dict(_restore_range)

        _restore_readiness = d.pop("restore_readiness", UNSET)
        restore_readiness: ManagedPostgresRestoreReadiness | Unset
        if isinstance(_restore_readiness, Unset):
            restore_readiness = UNSET
        else:
            restore_readiness = ManagedPostgresRestoreReadiness.from_dict(_restore_readiness)

        _latest_restore_verification = d.pop("latest_restore_verification", UNSET)
        latest_restore_verification: ManagedPostgresRestoreVerification | Unset
        if isinstance(_latest_restore_verification, Unset):
            latest_restore_verification = UNSET
        else:
            latest_restore_verification = ManagedPostgresRestoreVerification.from_dict(_latest_restore_verification)

        _latest_restore_drill = d.pop("latest_restore_drill", UNSET)
        latest_restore_drill: ManagedPostgresRestoreDrillRun | Unset
        if isinstance(_latest_restore_drill, Unset):
            latest_restore_drill = UNSET
        else:
            latest_restore_drill = ManagedPostgresRestoreDrillRun.from_dict(_latest_restore_drill)

        _latest_restore_drill_attempt = d.pop("latest_restore_drill_attempt", UNSET)
        latest_restore_drill_attempt: ManagedPostgresRestoreDrillRun | Unset
        if isinstance(_latest_restore_drill_attempt, Unset):
            latest_restore_drill_attempt = UNSET
        else:
            latest_restore_drill_attempt = ManagedPostgresRestoreDrillRun.from_dict(_latest_restore_drill_attempt)

        managed_postgres_database = cls(
            id=id,
            name=name,
            region=region,
            postgres_major=postgres_major,
            service_class=service_class,
            availability=availability,
            scale_to_zero=scale_to_zero,
            storage_limit_bytes=storage_limit_bytes,
            restore_window_seconds=restore_window_seconds,
            state=state,
            created_at=created_at,
            updated_at=updated_at,
            health=health,
            suspend_timeout_seconds=suspend_timeout_seconds,
            suspend_timeout_custom=suspend_timeout_custom,
            wake_with_app=wake_with_app,
            restore_source_database_id=restore_source_database_id,
            restore_point_in_time=restore_point_in_time,
            masked_branch=masked_branch,
            last_error_code=last_error_code,
            deleted_at=deleted_at,
            restorable_until=restorable_until,
            restore_slot_until=restore_slot_until,
            expires_at=expires_at,
            plan_excess=plan_excess,
            hold=hold,
            restore_range=restore_range,
            restore_readiness=restore_readiness,
            latest_restore_verification=latest_restore_verification,
            latest_restore_drill=latest_restore_drill,
            latest_restore_drill_attempt=latest_restore_drill_attempt,
        )

        managed_postgres_database.additional_properties = d
        return managed_postgres_database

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
