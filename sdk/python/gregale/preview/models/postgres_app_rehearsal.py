from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_app_rehearsal_cleanup import PostgresAppRehearsalCleanup, check_postgres_app_rehearsal_cleanup
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresAppRehearsal")


@_attrs_define
class PostgresAppRehearsal:
    """Lifecycle and evidence receipt for an isolated PostgreSQL app recovery rehearsal."""

    id: UUID
    app: str
    source_database_id: UUID
    deployment_id: str
    point_in_time: datetime.datetime
    status: str
    phase: str
    cleanup: PostgresAppRehearsalCleanup
    created_at: datetime.datetime
    scope: str | Unset = UNSET
    """Named source environment recorded for the admitted rehearsal."""
    project_id: UUID | Unset = UNSET
    """Project UUID recorded on the rehearsal receipt for a named scope."""
    environment_id: UUID | Unset = UNSET
    """Environment UUID retained on this rehearsal receipt."""
    source_status: str | Unset = UNSET
    """Current source review for a named scope. Values are current, changed, and unavailable."""
    source_code: str | Unset = UNSET
    """Reason the named source was changed or could not be verified."""
    failure_code: str | Unset = UNSET
    failure_phase: str | Unset = UNSET
    next_action: str | Unset = UNSET
    http_status: int | Unset = UNSET
    body_matched: bool | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    elapsed_ms: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app = self.app

        source_database_id = str(self.source_database_id)

        deployment_id = self.deployment_id

        point_in_time = self.point_in_time.isoformat()

        status = self.status

        phase = self.phase

        cleanup: str = self.cleanup

        created_at = self.created_at.isoformat()

        scope = self.scope

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        source_status = self.source_status

        source_code = self.source_code

        failure_code = self.failure_code

        failure_phase = self.failure_phase

        next_action = self.next_action

        http_status = self.http_status

        body_matched = self.body_matched

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        elapsed_ms = self.elapsed_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app": app,
                "source_database_id": source_database_id,
                "deployment_id": deployment_id,
                "point_in_time": point_in_time,
                "status": status,
                "phase": phase,
                "cleanup": cleanup,
                "created_at": created_at,
            }
        )
        if scope is not UNSET:
            field_dict["scope"] = scope
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if source_status is not UNSET:
            field_dict["source_status"] = source_status
        if source_code is not UNSET:
            field_dict["source_code"] = source_code
        if failure_code is not UNSET:
            field_dict["failure_code"] = failure_code
        if failure_phase is not UNSET:
            field_dict["failure_phase"] = failure_phase
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if body_matched is not UNSET:
            field_dict["body_matched"] = body_matched
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if elapsed_ms is not UNSET:
            field_dict["elapsed_ms"] = elapsed_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app = d.pop("app")

        source_database_id = UUID(d.pop("source_database_id"))

        deployment_id = d.pop("deployment_id")

        point_in_time = datetime.datetime.fromisoformat(d.pop("point_in_time"))

        status = d.pop("status")

        phase = d.pop("phase")

        cleanup = check_postgres_app_rehearsal_cleanup(d.pop("cleanup"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        scope = d.pop("scope", UNSET)

        _project_id = d.pop("project_id", UNSET)
        project_id: UUID | Unset
        if isinstance(_project_id, Unset):
            project_id = UNSET
        else:
            project_id = UUID(_project_id)

        _environment_id = d.pop("environment_id", UNSET)
        environment_id: UUID | Unset
        if isinstance(_environment_id, Unset):
            environment_id = UNSET
        else:
            environment_id = UUID(_environment_id)

        source_status = d.pop("source_status", UNSET)

        source_code = d.pop("source_code", UNSET)

        failure_code = d.pop("failure_code", UNSET)

        failure_phase = d.pop("failure_phase", UNSET)

        next_action = d.pop("next_action", UNSET)

        http_status = d.pop("http_status", UNSET)

        body_matched = d.pop("body_matched", UNSET)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        elapsed_ms = d.pop("elapsed_ms", UNSET)

        postgres_app_rehearsal = cls(
            id=id,
            app=app,
            source_database_id=source_database_id,
            deployment_id=deployment_id,
            point_in_time=point_in_time,
            status=status,
            phase=phase,
            cleanup=cleanup,
            created_at=created_at,
            scope=scope,
            project_id=project_id,
            environment_id=environment_id,
            source_status=source_status,
            source_code=source_code,
            failure_code=failure_code,
            failure_phase=failure_phase,
            next_action=next_action,
            http_status=http_status,
            body_matched=body_matched,
            finished_at=finished_at,
            elapsed_ms=elapsed_ms,
        )

        postgres_app_rehearsal.additional_properties = d
        return postgres_app_rehearsal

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
